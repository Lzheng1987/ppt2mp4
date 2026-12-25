package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// FFmpeg 封装 ffmpeg/ffprobe 调用，所有文件参数均相对 WorkDir
type FFmpeg struct {
	FFmpegPath  string
	FFprobePath string // 可为空
	WorkDir     string
}

// FindFFmpeg 查找 ffmpeg：依次在 exe 同目录、./bin、./ffmpeg、PATH 中查找
func FindFFmpeg(workDir string) (*FFmpeg, error) {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	candidates := []string{
		filepath.Join(exeDir, "ffmpeg.exe"),
		filepath.Join(exeDir, "bin", "ffmpeg.exe"),
		filepath.Join(exeDir, "ffmpeg", "ffmpeg.exe"),
		filepath.Join(workDir, "ffmpeg.exe"),
	}
	ffPath := ""
	for _, c := range candidates {
		if fileExists(c) {
			ffPath = c
			break
		}
	}
	if ffPath == "" {
		if p, err := exec.LookPath("ffmpeg.exe"); err == nil {
			ffPath = p
		} else if p, err := exec.LookPath("ffmpeg"); err == nil {
			ffPath = p
		}
	}
	if ffPath == "" {
		return nil, fmt.Errorf("未找到 ffmpeg.exe，请将其放在本程序同目录或加入 PATH")
	}

	probePath := ""
	probeCandidates := []string{
		strings.Replace(ffPath, "ffmpeg.exe", "ffprobe.exe", 1),
		filepath.Join(exeDir, "ffprobe.exe"),
		filepath.Join(exeDir, "bin", "ffprobe.exe"),
	}
	for _, c := range probeCandidates {
		if fileExists(c) {
			probePath = c
			break
		}
	}
	if probePath == "" {
		if p, err := exec.LookPath("ffprobe.exe"); err == nil {
			probePath = p
		} else if p, err := exec.LookPath("ffprobe"); err == nil {
			probePath = p
		}
	}

	return &FFmpeg{
		FFmpegPath:  ffPath,
		FFprobePath: probePath,
		WorkDir:     workDir,
	}, nil
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// run 执行 ffmpeg 命令，工作目录设为 WorkDir
func (f *FFmpeg) run(args ...string) error {
	cmd := exec.Command(f.FFmpegPath, args...)
	cmd.Dir = f.WorkDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg 执行失败: %w\n命令: ffmpeg %s\n输出: %s", err, strings.Join(args, " "), string(out))
	}
	return nil
}

// ProbeDuration 探测音频/视频时长（秒）
func (f *FFmpeg) ProbeDuration(file string) (float64, error) {
	if f.FFprobePath != "" {
		cmd := exec.Command(f.FFprobePath, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", file)
		cmd.Dir = f.WorkDir
		out, err := cmd.Output()
		if err == nil {
			s := strings.TrimSpace(string(out))
			if d, e := strconv.ParseFloat(s, 64); e == nil && d > 0 {
				return d, nil
			}
		}
	}
	// 回退：解析 ffmpeg -i 的 stderr
	cmd := exec.Command(f.FFmpegPath, "-i", file)
	cmd.Dir = f.WorkDir
	out, _ := cmd.CombinedOutput()
	re := regexp.MustCompile(`Duration:\s*(\d+):(\d+):(\d+(?:\.\d+)?)`)
	m := re.FindStringSubmatch(string(out))
	if m == nil {
		return 0, fmt.Errorf("无法探测 %s 的时长", file)
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	sec, _ := strconv.ParseFloat(m[3], 64)
	return float64(h)*3600 + float64(min)*60 + sec, nil
}

// segInput 描述一个幻灯片输入（图片+音频+时长）
type segInput struct {
	image    string // 相对 WorkDir 的图片路径
	audio    string // 相对 WorkDir 的音频路径，空表示静音
	hasAudio bool
	duration float64 // 秒
}

// RenderOnce 单次渲染管线：一次性把所有图片、音频、字幕、BGM 合成最终视频。
// 相比"分片段生成 + concat 拼接 + 最终渲染"三步法，单次渲染只重编码一次，
// 帧时间戳在 filter 内连续累加，杜绝切换处卡顿；BGM 用 stream_loop 循环
// 铺满全程，并由 -t 截断到视频总时长，保证连贯。
func (f *FFmpeg) RenderOnce(segs []segInput, srt string, useSub bool, bgm string, bgmVol float64, fps int, width int, out string) error {
	if len(segs) == 0 {
		return fmt.Errorf("没有可渲染的片段")
	}

	args := []string{"-y"}
	// 视频输入：每张图片用 -loop 1 -t 精确控制时长
	for _, s := range segs {
		args = append(args, "-loop", "1", "-framerate", strconv.Itoa(fps),
			"-t", strconv.FormatFloat(s.duration, 'f', 3, 64),
			"-i", s.image)
	}
	// 音频输入：有音频则输入对应文件，无音频用 anullsrc 占位
	audioInputIdx := len(segs) // 第一个音频输入的索引
	for _, s := range segs {
		if s.hasAudio {
			args = append(args, "-i", s.audio)
		} else {
			args = append(args, "-f", "lavfi", "-t", strconv.FormatFloat(s.duration, 'f', 3, 64),
				"-i", "anullsrc=channel_layout=stereo:sample_rate=44100")
		}
	}
	// BGM 输入：无限循环，靠 -t 全程时长截断
	bgmInputIdx := -1
	totalDur := 0.0
	for _, s := range segs {
		totalDur += s.duration
	}
	if bgm != "" {
		bgmInputIdx = audioInputIdx + len(segs)
		args = append(args, "-stream_loop", "-1", "-i", bgm)
	}

	// 构建 filter_complex
	var fc strings.Builder
	// 1) 视频流：统一缩放到目标宽度，保持比例，再 concat
	for i := range segs {
		fmt.Fprintf(&fc, "[%d:v]scale=%d:-2,setsar=1[v%d];", i, width, i)
	}
	// 视频拼接
	for i := range segs {
		fmt.Fprintf(&fc, "[v%d]", i)
	}
	fmt.Fprintf(&fc, "concat=n=%d:v=1:a=0[vcat];", len(segs))

	// 2) 音频流：统一为 44100Hz 立体声，再 concat
	for i := range segs {
		inIdx := audioInputIdx + i
		fmt.Fprintf(&fc, "[%d:a]aformat=sample_fmts=fltp:sample_rates=44100:channel_layouts=stereo[a%d];", inIdx, i)
	}
	for i := range segs {
		fmt.Fprintf(&fc, "[a%d]", i)
	}
	fmt.Fprintf(&fc, "concat=n=%d:v=0:a=1[acat];", len(segs))

	// 3) 字幕烧录到 [vcat]
	// 配色方案（libass 颜色格式 &HAABBGGRR，AA=不透明度 00透明→FF不透明）：
	//   - 主文字（PrimaryColour）  : &H00FFFFFF = 100% 不透明白（文字不加透明度）
	//   - 描边（OutlineColour）    : &H00000000 = 100% 不透明黑，强描边保证可读
	//   - 背景（BackColour）        : &H80000000 = 50% 不透明黑，半透明背景框
	// 显示效果：
	//   - Alignment=2 底部水平居中（居中不变）
	//   - MarginV = 视频高度的 2%（从底部上移 2%），通过 ffprobe 探测图片高度计算
	//   - subtitles 滤镜位于 filter graph 末段，渲染层级在画面顶层
	marginV := 22 // 默认按 1080p 估算（1080*2%≈22）
	if len(segs) > 0 && f.FFprobePath != "" {
		probeCmd := exec.Command(f.FFprobePath, "-v", "error", "-select_streams", "v:0",
			"-show_entries", "stream=height", "-of", "csv=p=0", segs[0].image)
		probeCmd.Dir = f.WorkDir
		if out, err := probeCmd.Output(); err == nil {
			if h, e := strconv.Atoi(strings.TrimSpace(string(out))); e == nil && h > 0 {
				marginV = int(float64(h) * 0.02)
			}
		}
	}
	if marginV < 10 {
		marginV = 10
	}
	subStyle := fmt.Sprintf("Fontname=Microsoft YaHei,Fontsize=26,Bold=1,PrimaryColour=&H00FFFFFF,OutlineColour=&H00000000,BackColour=&H80000000,BorderStyle=3,Outline=2,Shadow=0,Alignment=2,MarginV=%d", marginV)
	if useSub && srt != "" {
		fmt.Fprintf(&fc, "[vcat]subtitles=%s:force_style='%s'[vout];", srt, subStyle)
	}

	// 4) BGM 混音
	if bgm != "" {
		fmt.Fprintf(&fc, "[%d:a]volume=%f[bgm];[acat][bgm]amix=inputs=2:duration=first:dropout_transition=0[aout]", bgmInputIdx, bgmVol)
	}

	filterComplex := strings.TrimSuffix(fc.String(), ";")

	args = append(args, "-filter_complex", filterComplex)

	// 输出映射
	if useSub && srt != "" && bgm != "" {
		args = append(args, "-map", "[vout]", "-map", "[aout]")
	} else if useSub && srt != "" {
		args = append(args, "-map", "[vout]", "-map", "[acat]")
	} else if bgm != "" {
		args = append(args, "-map", "[vcat]", "-map", "[aout]")
	} else {
		args = append(args, "-map", "[vcat]", "-map", "[acat]")
	}

	// 编码参数
	args = append(args,
		"-c:v", "libx264", "-tune", "stillimage", "-pix_fmt", "yuv420p",
		"-r", strconv.Itoa(fps),
		"-c:a", "aac", "-b:a", "192k", "-ar", "44100", "-ac", "2",
		"-movflags", "+faststart",
	)

	// 用总时长截断（主要约束 BGM 循环输入）
	args = append(args, "-t", strconv.FormatFloat(totalDur, 'f', 3, 64))
	args = append(args, out)

	return f.run(args...)
}
