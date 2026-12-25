# ppt2mp4 · 郑同学-PPT转MP4工具

将 PowerPoint 演示文稿（`.ppt` / `.pptx`）一键转换为带讲解语音、字幕与背景音乐的 MP4 视频。通过 PowerPoint COM 自动化导出高清幻灯片与演讲者备注，再交给 FFmpeg 单次管线合成视频，避免片段拼接处的卡顿。

提供 **命令行** 与 **Web 图形界面** 两种使用方式，支持单个文件或整目录批量转换。

> 运行环境：Windows + 已安装 Microsoft Office PowerPoint + FFmpeg（依赖 COM 自动化，仅支持 Windows）。

## 功能特性

- **高保真导出**：调用本机 PowerPoint COM 接口导出每张幻灯片为 PNG（默认宽度 1920px，高度按比例自适应），同时读取演讲者备注作为讲解词。
- **多种 TTS 讲解语音**：
  | Provider | 说明 |
  | --- | --- |
  | `none` | 不启用语音，按设定秒数停留（默认 5 秒） |
  | `local` | 自定义本地 HTTP 服务，支持 GET（`{text}` 占位符）或 POST（JSON 模板支持 `{text}`、`{voice}`） |
  | `volc` | 火山引擎语音合成（需 AppID / Access Token / Cluster） |
  | `chattts` | 兼容 ChatTTS-ui 的 POST form-urlencoded 接口，长文本自动按字符数拆分多段合成后拼接，调用间留喘息间隔避免 GPU 崩溃 |
- **自动烧录字幕**：根据备注与片段实际时长生成 SRT，按语义断点拆成不超过 18 字的单行短句轮播；底部居中白色粗体 + 黑色描边/半透明底框，字号与边距自适应画面。
- **背景音乐混音**：可选本地音频文件循环铺满全程，音量 0~1 可调，时长自动截断与视频对齐。
- **单次 FFmpeg 管线**：一次性输入所有图片与音频，在 `filter_complex` 中统一缩放、拼接、烧录字幕与混音，只重编码一次；输出 H.264（`libx264` + `stillimage` + `yuv420p`）+ AAC 192kbps，带 `+faststart`。
- **Web 图形界面**：`web.html` 通过 `go:embed` 内嵌进可执行文件，无需额外静态文件；支持目录浏览选择、整目录批量转换、实时日志、进度显示与结果下载；配置自动保存到 exe 同目录 `config.json`。
- **临时文件自动清理**：默认在工作目录 `.ppt2mp4_temp` 中处理，完成后自动删除，可用 `-keep-temp` 保留排查。

## 环境要求

1. **Windows 系统**，已安装 **Microsoft Office PowerPoint**（COM 自动化 `PowerPoint.Application`）。
2. **FFmpeg**：将 `ffmpeg.exe` 放在本程序同目录、`bin/`、`ffmpeg/` 子目录，或加入系统 `PATH`；可选配套 `ffprobe.exe`（用于精确探测图片高度与音频时长，缺失时自动回退解析 `ffmpeg -i` 输出）。
3. **Go 1.26.1+**（仅源码编译需要；直接使用发布的可执行文件则不需要）。

## 快速开始

### 方式一：Web 界面（推荐）

```powershell
# 从源码构建
go build -o ppt2mp4.exe .

# 启动 Web 服务（默认 http://127.0.0.1:10005）
.\ppt2mp4.exe

# 指定监听地址与端口
.\ppt2mp4.exe -host 0.0.0.0 -port 8080
```

浏览器打开 `http://127.0.0.1:10005/`，选择 PPT 文件（或选择目录批量处理）、配置 TTS 与背景音乐后点击开始即可。

Web 模式下首次启动若 exe 同目录没有 `config.json`，可复制 `config.example.json` 改名为 `config.json` 再按需填写；也可直接在页面中配置并保存。**请勿将含真实 Access Token 的 `config.json` 提交到仓库。**

### 方式二：命令行

```powershell
# 单个文件，默认输出同名 .mp4
.\ppt2mp4.exe -i "C:\slides\demo.pptx"

# 指定输出、分辨率、帧率与停留时长
.\ppt2mp4.exe -i "C:\slides\demo.pptx" -o "C:\out\demo.mp4" -width 1920 -fps 30 -slide-duration 5

# 添加背景音乐
.\ppt2mp4.exe -i "C:\slides\demo.pptx" -bgm "C:\music\bgm.mp3" -bgm-volume 0.2

# 使用本地 HTTP TTS（GET 模式，URL 中 {text} 会被替换）
.\ppt2mp4.exe -i "C:\slides\demo.pptx" -tts-url "http://127.0.0.1:9966/tts?text={text}"

# 使用本地 HTTP TTS（POST 模式，JSON 模板支持 {text} 与 {voice}）
.\ppt2mp4.exe -i "C:\slides\demo.pptx" -tts-url "http://127.0.0.1:8000/tts" -tts-post "{\"text\":\"{text}\",\"voice\":\"{voice}\"}" -tts-voice "default" -tts-format "wav"

# 不烧录字幕 / 保留临时文件 / 自定义工作目录
.\ppt2mp4.exe -i "C:\slides\demo.pptx" -no-subtitle -keep-temp -workdir "C:\tmp\ppt2mp4"
```

### 命令行参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-i` | 空 | 输入 PPT/PPTX 文件路径；留空则启动 Web 界面 |
| `-o` | 与输入同目录同名 `.mp4` | 输出 MP4 文件路径 |
| `-width` | `1920` | 导出图片宽度（像素），高度按比例自适应 |
| `-fps` | `30` | 视频帧率 |
| `-slide-duration` | `5` | 无讲解幻灯片的停留秒数 |
| `-no-subtitle` | `false` | 不烧录字幕 |
| `-bgm` | 空 | 背景音乐文件路径（可选） |
| `-bgm-volume` | `0.2` | 背景音乐音量，0~1 |
| `-workdir` | 输出目录下 `.ppt2mp4_temp` | 临时文件工作目录 |
| `-keep-temp` | `false` | 保留临时文件 |
| `-tts-url` | 空 | 本地 TTS 服务地址，GET 模式可含 `{text}`；POST 模式为接口地址 |
| `-tts-post` | 空 | 非空则用 POST 调用 TTS，JSON 模板支持 `{text}`、`{voice}` |
| `-tts-voice` | `default` | TTS 说话人/音色，替换 `{voice}` |
| `-tts-format` | `wav` | TTS 响应音频格式，如 `wav`、`mp3` |
| `-host` | `127.0.0.1` | Web 服务监听地址 |
| `-port` | `10005` | Web 服务监听端口 |

> 火山引擎与 ChatTTS 的完整参数（AppID、Token、Cluster、音色、单段最大字符数等）可在 Web 界面中配置，或参考 `config.example.json` 写入 exe 同目录的 `config.json`。

## 处理流程

```text
1. 查找 ffmpeg / ffprobe
2. PowerPoint COM 打开 PPT，导出全部幻灯片 PNG 与演讲者备注
3. 若启用 TTS 且有备注：逐页合成讲解音频并探测时长；否则生成静音片段
4. 按备注与片段时长生成 SRT 字幕（长句拆分轮播）
5. FFmpeg 单次管线：缩放 -> 拼接 -> 烧录字幕 -> BGM 混音 -> H.264/AAC 编码
6. 输出 MP4，清理临时工作目录
```

## 项目结构

| 文件 | 说明 |
| --- | --- |
| `main.go` | 入口与命令行/Web 模式参数解析 |
| `pipeline.go` | 6 步转换主流程 `Convert` 与任务配置 `RunConfig` |
| `ppt.go` | PowerPoint COM 自动化导出幻灯片与备注（STA + `LockOSThread`） |
| `ffmpeg.go` | FFmpeg/FFprobe 查找、时长探测与单次渲染管线 |
| `subtitle.go` | 备注切分、单行字幕轮播与 SRT 生成 |
| `tts.go` | TTS 抽象接口及 `local` / `volc` / `chattts` 三种实现 |
| `web.go` | 内嵌页面、配置读写、目录浏览、批量转换与任务状态 API |
| `web.html` | Web 图形界面（原生 HTML/CSS/JS，`go:embed` 内嵌） |
| `config.example.json` | 配置文件示例（不含真实密钥与个人路径） |

## 注意事项

- PowerPoint COM 要求初始化 COM 的线程固定，代码中通过 `runtime.LockOSThread()` + `CoInitializeEx` 保证；转换过程中请勿手动关闭弹出的 PowerPoint 进程。
- 若提示 `未找到 ffmpeg.exe`，请下载 FFmpeg 并将 `ffmpeg.exe`（建议同时放 `ffprobe.exe`）放在程序同目录或加入 `PATH`。
- `config.json` 由 Web 界面自动读写且可能包含 TTS Access Token，已加入 `.gitignore`，请勿公开上传。
- 单张幻灯片没有任何备注时，该页按 `-slide-duration` 秒静音停留；没有备注则不生成字幕。

## 开源协议

[MIT](LICENSE) © 2026 郑同学
