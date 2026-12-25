package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
)

func main() {
	// 命令行模式参数
	input := flag.String("i", "", "输入 PPT/PPTX 文件路径（留空则启动 Web 界面）")
	output := flag.String("o", "", "输出 MP4 文件路径（默认与输入同目录同名 .mp4）")
	width := flag.Int("width", 1920, "导出图片宽度（像素），高度按比例自适应")
	fps := flag.Int("fps", 30, "视频帧率")
	slideDuration := flag.Float64("slide-duration", 5, "无讲解幻灯片的停留秒数")
	noSub := flag.Bool("no-subtitle", false, "不烧录字幕")
	bgm := flag.String("bgm", "", "背景音乐文件路径（可选）")
	bgmVolume := flag.Float64("bgm-volume", 0.2, "背景音乐音量 0~1")
	workdir := flag.String("workdir", "", "工作目录（临时文件，默认输出目录下 .ppt2mp4_temp）")
	keepTemp := flag.Bool("keep-temp", false, "保留临时文件")

	// TTS 参数（命令行模式：本地 HTTP）
	ttsURL := flag.String("tts-url", "", "本地 TTS 服务地址。GET 模式可含 {text} 占位符；POST 模式为接口地址")
	ttsPost := flag.String("tts-post", "", "非空则用 POST 调用 TTS，JSON 模板，支持 {text} {voice} 占位符")
	ttsVoice := flag.String("tts-voice", "default", "TTS 说话人/音色，替换 {voice}")
	ttsFormat := flag.String("tts-format", "wav", "TTS 响应音频格式：wav、mp3 等")

	// Web 模式参数
	port := flag.Int("port", 10005, "Web 服务监听端口")
	host := flag.String("host", "127.0.0.1", "Web 服务监听地址")

	flag.Parse()

	// 模式判断：未指定 -i 则启动 Web 界面
	if *input == "" {
		startWeb(*host, *port)
		return
	}

	// 命令行模式
	runCLI(input, output, width, fps, slideDuration, noSub, bgm, bgmVolume, workdir, keepTemp, ttsURL, ttsPost, ttsVoice, ttsFormat)
}

func startWeb(host string, port int) {
	addr := host + ":" + strconv.Itoa(port)
	fmt.Printf("[ppt2mp4] Web 服务启动中: http://%s/\n", addr)
	fmt.Println("[ppt2mp4] 浏览器访问上述地址即可使用图形界面。按 Ctrl+C 退出。")
	srv := NewWebServer()
	if err := srv.Start(addr); err != nil {
		fmt.Fprintf(os.Stderr, "[ppt2mp4] Web 服务启动失败: %v\n", err)
		os.Exit(1)
	}
}

func runCLI(input, output *string, width, fps *int, slideDuration *float64, noSub *bool, bgm *string, bgmVolume *float64, workdir *string, keepTemp *bool, ttsURL, ttsPost, ttsVoice, ttsFormat *string) {
	if _, err := os.Stat(*input); err != nil {
		fail("输入文件不存在: %v", err)
	}

	ttsCfg := TTSConfig{Provider: "none"}
	if *ttsURL != "" {
		ttsCfg = TTSConfig{
			Provider:    "local",
			LocalURL:    *ttsURL,
			LocalPost:   *ttsPost,
			LocalVoice:  *ttsVoice,
			LocalFormat: *ttsFormat,
		}
	}

	cfg := RunConfig{
		Input:         *input,
		Output:        *output,
		Width:         *width,
		FPS:           *fps,
		SlideDuration: *slideDuration,
		NoSubtitle:    *noSub,
		BGM:           *bgm,
		BGMVolume:     *bgmVolume,
		WorkDir:       *workdir,
		KeepTemp:      *keepTemp,
		TTS:           ttsCfg,
	}
	if err := Convert(cfg, func(format string, args ...interface{}) {
		fmt.Printf("[ppt2mp4] "+format+"\n", args...)
	}); err != nil {
		fail("%v", err)
	}
}

func fail(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "[ppt2mp4] 错误: "+format+"\n", args...)
	os.Exit(1)
}
