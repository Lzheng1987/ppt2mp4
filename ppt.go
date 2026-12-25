package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

// SlideInfo 单张幻灯片的导出结果
type SlideInfo struct {
	Index     int    // 从 1 开始
	ImagePath string // 导出的 PNG 路径
	Notes     string // 讲解备注文本
}

// PPTExporter 通过 PowerPoint COM 自动化导出幻灯片
type PPTExporter struct {
	app *ole.IDispatch
}

// NewPPTExporter 启动 PowerPoint 进程。
// 必须在调用线程上初始化 COM 并锁定 OS 线程：Go 的 goroutine 会在不同
// OS 线程间迁移，而 COM 初始化与对象调用必须位于同一个线程，否则会报
// "尚未调用 CoInitialize"。这里用 LockOSThread 把后续所有 COM 调用
// 绑定到当前线程，Close 时再解锁。
func NewPPTExporter() (*PPTExporter, error) {
	runtime.LockOSThread()
	// 优先用 STA（Apartment Threading），PowerPoint COM 推荐 STA；
	// 若当前线程已是 MTA（极少见），回退到 MTA。
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		if err2 := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err2 != nil {
			runtime.UnlockOSThread()
			return nil, fmt.Errorf("CoInitialize 失败: %w（请确认本机已安装 Microsoft Office PowerPoint）", err)
		}
	}
	unknown, err := oleutil.CreateObject("PowerPoint.Application")
	if err != nil {
		ole.CoUninitialize()
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("创建 PowerPoint.Application 失败: %w（请确认本机已安装 Microsoft Office PowerPoint）", err)
	}
	app, err := unknown.QueryInterface(ole.IID_IDispatch)
	unknown.Release()
	if err != nil {
		ole.CoUninitialize()
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("获取 PowerPoint IDispatch 失败: %w", err)
	}
	// 尝试隐藏窗口（部分版本不支持，忽略错误）
	_, _ = oleutil.PutProperty(app, "Visible", 0)
	return &PPTExporter{app: app}, nil
}

// Close 退出 PowerPoint 并释放 COM 资源
func (p *PPTExporter) Close() {
	if p.app != nil {
		_, _ = oleutil.CallMethod(p.app, "Quit")
		p.app.Release()
		p.app = nil
		ole.CoUninitialize()
		runtime.UnlockOSThread()
	}
}

func varInt(v *ole.VARIANT) int {
	switch t := v.Value().(type) {
	case int:
		return t
	case int32:
		return int(t)
	case int64:
		return int(t)
	case float64:
		return int(t)
	default:
		return 0
	}
}

func varFloat(v *ole.VARIANT) float64 {
	switch t := v.Value().(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int32:
		return float64(t)
	case int64:
		return float64(t)
	default:
		return 0
	}
}

// Export 打开 pptxPath，逐张导出图片到 outDir，并提取备注文本。
// targetWidth 为导出图片的目标宽度（像素），高度按比例自适应。
func (p *PPTExporter) Export(pptxPath string, outDir string, targetWidth int) ([]SlideInfo, error) {
	absPath, err := filepath.Abs(pptxPath)
	if err != nil {
		return nil, err
	}
	// PowerPoint.Application 没有 Open 方法，需通过 Presentations 集合调用：
	// Presentations.Open(FileName, ReadOnly, Untitled, WithWindow)
	presListVar, err := oleutil.GetProperty(p.app, "Presentations")
	if err != nil {
		return nil, fmt.Errorf("获取 Presentations 集合失败: %w", err)
	}
	presList := presListVar.ToIDispatch()
	defer presList.Release()

	// ReadOnly=-1(msoTrue), Untitled=0(msoFalse), WithWindow=0(msoFalse,不弹窗)
	presVar, err := oleutil.CallMethod(presList, "Open", absPath, -1, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("打开演示文稿失败: %w（路径: %s）", err, absPath)
	}
	pres := presVar.ToIDispatch()
	defer func() {
		_, _ = oleutil.CallMethod(pres, "Close")
		pres.Release()
	}()

	// 计算导出高度，保持宽高比
	ps, err := oleutil.GetProperty(pres, "PageSetup")
	if err != nil {
		return nil, fmt.Errorf("读取 PageSetup 失败: %w", err)
	}
	swVar, _ := oleutil.GetProperty(ps.ToIDispatch(), "SlideWidth")
	shVar, _ := oleutil.GetProperty(ps.ToIDispatch(), "SlideHeight")
	ps.ToIDispatch().Release()
	sw := varFloat(swVar)
	sh := varFloat(shVar)
	targetHeight := 1080
	if sw > 0 && sh > 0 {
		targetHeight = int(float64(targetWidth) * sh / sw)
		// 强制偶数，避免 yuv420p 报错
		if targetHeight%2 != 0 {
			targetHeight++
		}
	}

	slides, err := oleutil.GetProperty(pres, "Slides")
	if err != nil {
		return nil, fmt.Errorf("读取 Slides 集合失败: %w", err)
	}
	defer slides.ToIDispatch().Release()

	countVar, err := oleutil.GetProperty(slides.ToIDispatch(), "Count")
	if err != nil {
		return nil, fmt.Errorf("读取幻灯片数量失败: %w", err)
	}
	total := varInt(countVar)

	result := make([]SlideInfo, 0, total)
	for i := 1; i <= total; i++ {
		slideVar, err := oleutil.CallMethod(slides.ToIDispatch(), "Item", i)
		if err != nil {
			return nil, fmt.Errorf("读取第 %d 张幻灯片失败: %w", i, err)
		}
		slide := slideVar.ToIDispatch()

		imgPath := filepath.Join(outDir, fmt.Sprintf("slide_%03d.png", i))
		_, err = oleutil.CallMethod(slide, "Export", imgPath, "PNG", targetWidth, targetHeight)
		if err != nil {
			slide.Release()
			return nil, fmt.Errorf("导出第 %d 张幻灯片图片失败: %w", i, err)
		}

		notes := extractNotes(slide)

		slide.Release()
		result = append(result, SlideInfo{
			Index:     i,
			ImagePath: imgPath,
			Notes:     notes,
		})
	}
	return result, nil
}

// extractNotes 从幻灯片的 NotesPage 中提取讲解备注文本。
// 仅读取正文占位符（PlaceholderFormat.Type == 2, ppPlaceholderBody），
// 以及用户手动添加的文本框；跳过页码、页眉、页脚、日期等占位符。
func extractNotes(slide *ole.IDispatch) string {
	notesVar, err := oleutil.GetProperty(slide, "NotesPage")
	if err != nil {
		return ""
	}
	notesPage := notesVar.ToIDispatch()
	defer notesPage.Release()

	shapesVar, err := oleutil.GetProperty(notesPage, "Shapes")
	if err != nil {
		return ""
	}
	shapes := shapesVar.ToIDispatch()
	defer shapes.Release()

	countVar, err := oleutil.GetProperty(shapes, "Count")
	if err != nil {
		return ""
	}
	count := varInt(countVar)

	var sb strings.Builder
	for i := 1; i <= count; i++ {
		shapeVar, err := oleutil.CallMethod(shapes, "Item", i)
		if err != nil {
			continue
		}
		shape := shapeVar.ToIDispatch()
		text := readNotesShapeText(shape)
		shape.Release()
		if text != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(text)
		}
	}
	return strings.TrimSpace(sb.String())
}

// readNotesShapeText 读取备注页中某形状的文本，按占位符类型过滤
func readNotesShapeText(shape *ole.IDispatch) string {
	// shape.Type：MsoShapeType，msoPlaceholder=14
	typeVar, err := oleutil.GetProperty(shape, "Type")
	if err == nil {
		st := varInt(typeVar)
		if st == 14 { // 占位符
			phVar, err := oleutil.GetProperty(shape, "PlaceholderFormat")
			if err == nil {
				ph := phVar.ToIDispatch()
				phTypeVar, err := oleutil.GetProperty(ph, "Type")
				ph.Release()
				if err == nil {
					phType := varInt(phTypeVar)
					// 2 = ppPlaceholderBody（备注正文），其余（页码12/页眉13/页脚14/日期15/标题1 等）跳过
					if phType != 2 {
						return ""
					}
				}
			}
		}
	}
	return readShapeText(shape)
}

// readShapeText 读取一个形状的文本（若存在文本框且有文本）
func readShapeText(shape *ole.IDispatch) string {
	hasTFVar, err := oleutil.GetProperty(shape, "HasTextFrame")
	if err != nil {
		return ""
	}
	// msoTrue=-1, msoFalse=0
	if varInt(hasTFVar) != -1 {
		return ""
	}
	tfVar, err := oleutil.GetProperty(shape, "TextFrame")
	if err != nil {
		return ""
	}
	tf := tfVar.ToIDispatch()
	defer tf.Release()

	hasTextVar, err := oleutil.GetProperty(tf, "HasText")
	if err != nil || varInt(hasTextVar) != -1 {
		return ""
	}
	trVar, err := oleutil.GetProperty(tf, "TextRange")
	if err != nil {
		return ""
	}
	tr := trVar.ToIDispatch()
	defer tr.Release()

	textVar, err := oleutil.GetProperty(tr, "Text")
	if err != nil {
		return ""
	}
	return textVar.ToString()
}
