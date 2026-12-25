package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RunConfig 转换任务的全部配置
type RunConfig struct {
	Input          string
	Output         string
	Width          int
	FPS            int
	SlideDuration  float64
	NoSubtitle     bool
	BGM            string
	BGMVolume      float64
	WorkDir        string
	KeepTemp       bool
	TTS            TTSConfig
}

// Convert 执行完整转换流程。logger 用于输出进度日志（可为 nil）。
func Convert(cfg RunConfig, logger func(format string, args ...interface{})) error {
	logf := func(format string, args ...interface{}) {
		if logger != nil {
			logger(format, args...)
		}
	}
	fail := func(format string, args ...interface{}) error {
		return fmt.Errorf(format, args...)
	}

	if cfg.Input == "" {
		return fail("必须指定输入文件 -i")
	}
	if _, err := os.Stat(cfg.Input); err != nil {
		return fail("输入文件不存在: %v", err)
	}

	outPath := cfg.Output
	if outPath == "" {
		base := strings.TrimSuffix(filepath.Base(cfg.Input), filepath.Ext(cfg.Input))
		outPath = filepath.Join(filepath.Dir(cfg.Input), base+".mp4")
	}
	outPath, _ = filepath.Abs(outPath)
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return fail("创建输出目录失败: %v", err)
	}

	wdir := cfg.WorkDir
	if wdir == "" {
		wdir = filepath.Join(filepath.Dir(outPath), ".ppt2mp4_temp")
	}
	wdir, _ = filepath.Abs(wdir)
	if err := os.MkdirAll(wdir, 0755); err != nil {
		return fail("创建工作目录失败: %v", err)
	}
	if !cfg.KeepTemp {
		defer os.RemoveAll(wdir)
	}

	logf("步骤 1/6: 查找 ffmpeg ...")
	ff, err := FindFFmpeg(wdir)
	if err != nil {
		return err
	}
	logf("  ffmpeg: %s", ff.FFmpegPath)

	logf("步骤 2/6: 启动 PowerPoint 导出幻灯片与备注 ...")
	exporter, err := NewPPTExporter()
	if err != nil {
		return err
	}
	defer exporter.Close()
	slides, err := exporter.Export(cfg.Input, wdir, cfg.Width)
	if err != nil {
		return err
	}
	logf("  共导出 %d 张幻灯片", len(slides))

	notesCount := 0
	for _, s := range slides {
		if strings.TrimSpace(s.Notes) != "" {
			notesCount++
		}
	}

	var provider TTSProvider
	if cfg.TTS.Provider != "" && cfg.TTS.Provider != "none" && notesCount > 0 {
		p, err := BuildProvider(cfg.TTS)
		if err != nil {
			return fail("TTS 配置错误: %v", err)
		}
		provider = p
		logf("步骤 3/6: 合成讲解语音（%d 张含备注，provider=%s）...", notesCount, provider.Name())
	} else {
		logf("步骤 3/6: 未启用 TTS 或无备注，使用静音片段（每张 %.1fs）", cfg.SlideDuration)
	}

	type seg struct {
		image    string
		audio    string
		hasAudio bool
		duration float64
	}
	segs := make([]seg, 0, len(slides))
	for i, s := range slides {
		notes := strings.TrimSpace(s.Notes)
		if provider != nil && notes != "" {
			// ChatTTS 连续合成时 GPU 易崩，调用间留 1 秒喘息
			if i > 0 && provider.Name() == "chattts" {
				time.Sleep(time.Second)
			}
			ext := audioExt(cfg.TTS, provider.Name())
			audioName := fmt.Sprintf("tts_%03d.%s", i+1, ext)
			audioPath := filepath.Join(wdir, audioName)
			logf("  [%d/%d] 合成语音 ...", i+1, len(slides))
			if err := provider.Synthesize(notes, audioPath); err != nil {
				return fail("第 %d 张幻灯片 TTS 失败: %v", i+1, err)
			}
			dur, err := ff.ProbeDuration(audioName)
			if err != nil {
				return fail("第 %d 张幻灯片探测音频时长失败: %v", i+1, err)
			}
			segs = append(segs, seg{image: s.ImagePath, audio: audioName, hasAudio: true, duration: dur})
		} else {
			segs = append(segs, seg{image: s.ImagePath, audio: "", hasAudio: false, duration: cfg.SlideDuration})
		}
	}

	useSub := !cfg.NoSubtitle
	srtName := "subs.srt"

	// 字幕基于音频时长生成（与最终渲染的片段时长一致）
	if useSub {
		durations := make([]float64, 0, len(segs))
		for _, sg := range segs {
			durations = append(durations, sg.duration)
		}
		entries := buildSubtitles(slides, durations)
		if len(entries) > 0 {
			if err := os.WriteFile(filepath.Join(wdir, srtName), []byte(writeSRT(entries)), 0644); err != nil {
				return fail("写入字幕文件失败: %v", err)
			}
			logf("步骤 4/6: 生成字幕 %d 条", len(entries))
		} else {
			useSub = false
			logf("步骤 4/6: 无备注文本，跳过字幕")
		}
	} else {
		logf("步骤 4/6: 已禁用字幕")
	}

	logf("步骤 5/6: 渲染视频（单次管线，避免切换卡顿）...")
	bgmPath := ""
	if cfg.BGM != "" {
		if _, err := os.Stat(cfg.BGM); err != nil {
			return fail("背景音乐文件不存在: %v", err)
		}
		bgmPath, _ = filepath.Abs(cfg.BGM)
	}
	srtArg := ""
	if useSub {
		srtArg = srtName
	}
	// 构造 segInput 数组，图片路径转为相对 WorkDir 的 basename
	inputs := make([]segInput, 0, len(segs))
	for _, sg := range segs {
		inputs = append(inputs, segInput{
			image:    filepath.Base(sg.image),
			audio:    sg.audio,
			hasAudio: sg.hasAudio,
			duration: sg.duration,
		})
	}
	if err := ff.RenderOnce(inputs, srtArg, useSub, bgmPath, cfg.BGMVolume, cfg.FPS, cfg.Width, outPath); err != nil {
		return fail("渲染失败: %v", err)
	}

	logf("步骤 6/6: 完成！输出: %s", outPath)
	return nil
}

// audioExt 根据配置返回音频文件扩展名
func audioExt(cfg TTSConfig, name string) string {
	switch name {
	case "volc":
		if cfg.VolcFormat != "" {
			return cfg.VolcFormat
		}
		return "mp3"
	case "chattts":
		if cfg.ChatTTSFormat != "" {
			return cfg.ChatTTSFormat
		}
		return "wav"
	default:
		if cfg.LocalFormat != "" {
			return cfg.LocalFormat
		}
		return "wav"
	}
}
