package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TTSProvider TTS 合成抽象接口
type TTSProvider interface {
	// Synthesize 将文本合成音频并写入 outPath
	Synthesize(text string, outPath string) error
	// Name 返回 provider 名称（用于日志）
	Name() string
}

// TTSConfig 聚合所有 TTS 配置，Provider 指定使用哪一种
type TTSConfig struct {
	Provider string `json:"provider"` // none | local | volc | chattts

	// 本地 HTTP TTS
	LocalURL     string `json:"local_url,omitempty"`
	LocalPost    string `json:"local_post,omitempty"`
	LocalVoice   string `json:"local_voice,omitempty"`
	LocalFormat  string `json:"local_format,omitempty"`

	// 火山引擎 TTS
	VolcAppID    string `json:"volc_app_id,omitempty"`
	VolcToken    string `json:"volc_token,omitempty"`
	VolcCluster  string `json:"volc_cluster,omitempty"`
	VolcVoice    string `json:"volc_voice,omitempty"`
	VolcFormat   string `json:"volc_format,omitempty"`

	// ChatTTS（本地服务）
	ChatTTSURL    string `json:"chattts_url,omitempty"`
	ChatTTSVoice  string `json:"chattts_voice,omitempty"`
	ChatTTSFormat string `json:"chattts_format,omitempty"`
	// ChatTTS 单段合成最大字符数（超出会自动拆分多段合成再拼接），默认 55
	ChatTTSMaxRunes int `json:"chattts_max_runes,omitempty"`
	// ChatTTS infer_max_new_token，默认 2048
	ChatTTSMaxToken int `json:"chattts_max_token,omitempty"`
}

// BuildProvider 根据 TTSConfig 构造对应 Provider
func BuildProvider(cfg TTSConfig) (TTSProvider, error) {
	switch cfg.Provider {
	case "", "none":
		return nil, nil
	case "local":
		if cfg.LocalURL == "" {
			return nil, fmt.Errorf("本地 TTS 缺少 URL")
		}
		return &LocalTTSProvider{
			URL:    cfg.LocalURL,
			Post:   cfg.LocalPost,
			Voice:  cfg.LocalVoice,
			Format: cfg.LocalFormat,
		}, nil
	case "volc":
		if cfg.VolcAppID == "" || cfg.VolcToken == "" || cfg.VolcCluster == "" {
			return nil, fmt.Errorf("火山引擎 TTS 需要 app_id、token、cluster")
		}
		return &VolcTTSProvider{
			AppID:   cfg.VolcAppID,
			Token:   cfg.VolcToken,
			Cluster: cfg.VolcCluster,
			Voice:   cfg.VolcVoice,
			Format:  cfg.VolcFormat,
		}, nil
	case "chattts":
		if cfg.ChatTTSURL == "" {
			return nil, fmt.Errorf("ChatTTS 缺少服务地址")
		}
		maxRunes := cfg.ChatTTSMaxRunes
		if maxRunes <= 0 {
			maxRunes = chatttsDefaultMaxRunes
		}
		maxToken := cfg.ChatTTSMaxToken
		if maxToken <= 0 {
			maxToken = chatttsDefaultMaxToken
		}
		return &ChatTTSProvider{
			URL:      cfg.ChatTTSURL,
			Voice:    cfg.ChatTTSVoice,
			Format:   cfg.ChatTTSFormat,
			MaxRunes: maxRunes,
			MaxToken: maxToken,
		}, nil
	default:
		return nil, fmt.Errorf("未知 TTS provider: %s", cfg.Provider)
	}
}

// ===================== 本地 HTTP TTS =====================

// LocalTTSProvider 兼容自定义 HTTP 接口的本地 TTS 服务
type LocalTTSProvider struct {
	URL    string
	Post   string
	Voice  string
	Format string
}

func (p *LocalTTSProvider) Name() string { return "local" }

func (p *LocalTTSProvider) Synthesize(text string, outPath string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("待合成文本为空")
	}
	cli := &http.Client{Timeout: 120 * time.Second}

	var resp *http.Response
	var err error
	if p.Post != "" {
		body := strings.ReplaceAll(p.Post, "{text}", jsonEscape(text))
		body = strings.ReplaceAll(body, "{voice}", jsonEscape(p.Voice))
		req, err := http.NewRequest(http.MethodPost, p.URL, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err = cli.Do(req)
	} else {
		u := p.URL
		if strings.Contains(u, "{text}") {
			u = strings.ReplaceAll(u, "{text}", url.QueryEscape(text))
		} else if strings.Contains(u, "?") {
			u = u + "&text=" + url.QueryEscape(text)
		} else {
			u = u + "?text=" + url.QueryEscape(text)
		}
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		resp, err = cli.Do(req)
	}
	if err != nil {
		return fmt.Errorf("本地 TTS 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		buf, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("本地 TTS 返回 %d: %s", resp.StatusCode, string(buf))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("本地 TTS 返回空数据")
	}
	return os.WriteFile(outPath, data, 0644)
}

// ===================== 火山引擎 TTS =====================

// VolcTTSProvider 调用火山引擎语音合成 HTTP API
type VolcTTSProvider struct {
	AppID   string
	Token   string
	Cluster string
	Voice   string
	Format  string
}

func (p *VolcTTSProvider) Name() string { return "volc" }

const volcTTSURL = "https://openspeech.bytedance.com/api/v1/tts"

func (p *VolcTTSProvider) Synthesize(text string, outPath string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("待合成文本为空")
	}
	voice := p.Voice
	if voice == "" {
		voice = "BV001_streaming"
	}
	enc := strings.ToLower(p.Format)
	if enc == "" {
		enc = "mp3"
	}
	reqID, err := uuid4()
	if err != nil {
		return err
	}
	body := map[string]interface{}{
		"app":   map[string]string{"appid": p.AppID, "token": "access_token", "cluster": p.Cluster},
		"user":  map[string]string{"uid": "ppt2mp4"},
		"audio": map[string]interface{}{"voice_type": voice, "encoding": enc, "speed_ratio": 1.0, "volume_ratio": 1.0, "pitch_ratio": 1.0},
		"request": map[string]interface{}{"reqid": reqID, "text": text, "operation": "query"},
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, volcTTSURL, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer;"+p.Token)
	cli := &http.Client{Timeout: 120 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return fmt.Errorf("火山 TTS 请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("火山 TTS 响应解析失败: %w", err)
	}
	if r.Code != 3000 || r.Data == "" {
		return fmt.Errorf("火山 TTS 失败 code=%d message=%s\n原始响应: %s\n排查建议: 1) 确认已在火山引擎控制台开通语音合成; 2) 确认 voice_type 已授权(免费可用 BV001_streaming/BV002_streaming); 3) 确认 cluster 与开通版本匹配(标准版 volcano_tts / 大模型版 volcano_mega_tts)",
			r.Code, r.Message, string(raw))
	}
	audio, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil {
		return fmt.Errorf("火山 TTS base64 解码失败: %w", err)
	}
	return os.WriteFile(outPath, audio, 0644)
}

// uuid4 生成随机 uuid v4 字符串
func uuid4() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// ===================== ChatTTS =====================

// ChatTTSProvider 调用本地 ChatTTS WebUI 服务（如 ChatTTS-ui）。
// 接口约定：POST form-urlencoded 到 {URL}（通常为 http://127.0.0.1:9966/tts），
// 参数包含 text/voice/speed/temperature 等；响应为 JSON：
//   成功: {"code":0,"msg":"ok","audio_files":[{"filename":"...","url":"http://.../xxx.wav"}]}
//   失败: {"code":1,"msg":"error"}
// 合成后需从 audio_files[0].url 二次下载音频文件。
type ChatTTSProvider struct {
	URL      string
	Voice    string
	Format   string
	MaxRunes int // 单段最大字符数，默认 55
	MaxToken int // infer_max_new_token，默认 2048
}

func (p *ChatTTSProvider) Name() string { return "chattts" }

// chatttsDefaultMaxRunes 默认单段最大字符数
const chatttsDefaultMaxRunes = 55

// chatttsDefaultMaxToken 默认 infer_max_new_token
const chatttsDefaultMaxToken = 2048

func (p *ChatTTSProvider) Synthesize(text string, outPath string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("待合成文本为空")
	}

	// 按配置的 MaxRunes 预拆分长文本，每段单独合成后拼接
	maxRunes := p.MaxRunes
	if maxRunes <= 0 {
		maxRunes = chatttsDefaultMaxRunes
	}
	pieces := splitForTTS(text, maxRunes)
	if len(pieces) == 0 {
		return fmt.Errorf("文本拆分后为空")
	}

	// 单段直接合成
	if len(pieces) == 1 {
		return p.synthesizeOne(pieces[0], outPath)
	}

	// 多段：分别合成到临时文件，再用 ffmpeg concat 拼接
	tmpDir := filepath.Dir(outPath)
	base := strings.TrimSuffix(filepath.Base(outPath), filepath.Ext(outPath))
	ext := filepath.Ext(outPath)
	if ext == "" {
		ext = ".wav"
	}
	var tmpFiles []string
	var tmpPaths []string
	for i, piece := range pieces {
		tmpName := fmt.Sprintf("%s_part_%03d%s", base, i+1, ext)
		tmpPath := filepath.Join(tmpDir, tmpName)
		tmpFiles = append(tmpFiles, tmpName)
		tmpPaths = append(tmpPaths, tmpPath)
		if err := p.synthesizeOne(piece, tmpPath); err != nil {
			// 清理已生成的临时文件
			for _, t := range tmpPaths {
				os.Remove(t)
			}
			return fmt.Errorf("第 %d/%d 段合成失败: %w", i+1, len(pieces), err)
		}
	}
	defer func() {
		// 拼接完成后清理临时分片
		for _, t := range tmpPaths {
			os.Remove(t)
		}
	}()

	// 用 ffmpeg concat demuxer 拼接音频分片
	listFile := filepath.Join(tmpDir, base+"_concat_list.txt")
	var sb strings.Builder
	for _, f := range tmpFiles {
		fmt.Fprintf(&sb, "file '%s'\n", f)
	}
	if err := os.WriteFile(listFile, []byte(sb.String()), 0644); err != nil {
		return err
	}
	defer os.Remove(listFile)

	// 创建 FFmpeg 实例（自动查找 ffmpeg 可执行文件）
	ff, err := FindFFmpeg(tmpDir)
	if err != nil {
		return fmt.Errorf("查找 ffmpeg 失败: %w", err)
	}
	concatArgs := []string{"-y", "-f", "concat", "-safe", "0", "-i", base + "_concat_list.txt",
		"-c", "copy", outPath}
	if err := ff.run(concatArgs...); err != nil {
		// copy 失败则重编码
		concatArgs = []string{"-y", "-f", "concat", "-safe", "0", "-i", base + "_concat_list.txt",
			"-c:a", "pcm_s16le", outPath}
		if err := ff.run(concatArgs...); err != nil {
			return fmt.Errorf("拼接分片音频失败: %w", err)
		}
	}
	return nil
}

// splitForTTS 把长文本按 maxLen 字符拆分为多段，优先在标点/空格处断开。
func splitForTTS(text string, maxLen int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	runes := []rune(text)
	if len(runes) <= maxLen {
		return []string{text}
	}
	var pieces []string
	for len(runes) > 0 {
		end := maxLen
		if end > len(runes) {
			end = len(runes)
		}
		if len(runes) > end {
			// 在 [end/2, end] 找最后一个标点/空格作为断点
			breakPoint := -1
			for i := end; i >= end/2; i-- {
				if isTTSBreakPoint(runes[i-1]) {
					breakPoint = i
					break
				}
			}
			if breakPoint > 0 {
				end = breakPoint
			}
		}
		piece := strings.TrimSpace(string(runes[:end]))
		if piece != "" {
			pieces = append(pieces, piece)
		}
		runes = runes[end:]
	}
	return pieces
}

func isTTSBreakPoint(r rune) bool {
	switch r {
	case '，', '。', '！', '？', '、', '；', ',', '.', '!', '?', ';', ' ', '　', '\n', '\t':
		return true
	}
	return false
}

// synthesizeOne 合成单段文本（不超过 token 限制），写入 outPath
func (p *ChatTTSProvider) synthesizeOne(text string, outPath string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("待合成文本为空")
	}
	voice := p.Voice
	if voice == "" {
		voice = "default"
	}
	// 智能补全 URL：若只填了 host:port（无路径或路径为 /），自动补 /tts
	ttsURL := p.URL
	if u, err := url.Parse(ttsURL); err == nil {
		path := strings.TrimRight(u.Path, "/")
		if path == "" {
			u.Path = "/tts"
			ttsURL = u.String()
		}
	}
	// 构造 form-urlencoded 表单
	form := url.Values{}
	form.Set("text", text)
	form.Set("prompt", "")
	form.Set("voice", voice)
	form.Set("speed", "5")
	form.Set("temperature", "0.3")
	form.Set("top_p", "0.7")
	form.Set("top_k", "20")
	form.Set("refine_max_new_token", "384")
	maxToken := p.MaxToken
	if maxToken <= 0 {
		maxToken = chatttsDefaultMaxToken
	}
	form.Set("infer_max_new_token", strconv.Itoa(maxToken))
	form.Set("text_seed", "42")
	form.Set("skip_refine", "0")
	form.Set("is_stream", "0")
	form.Set("custom_voice", "0")

	cli := &http.Client{Timeout: 300 * time.Second} // ChatTTS 合成较慢，给足超时

	// ChatTTS 连续合成时 GPU 易出现 500（torch.manual_seed 崩溃），加重试。
	// 第 1 次失败后等 5s，第 2 次失败后等 20s，再失败才放弃。
	var raw []byte
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		// 每次循环重建 request（body 是一次性 Reader）
		req, _ := http.NewRequest(http.MethodPost, ttsURL, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, doErr := cli.Do(req)
		if doErr != nil {
			lastErr = fmt.Errorf("ChatTTS 请求失败: %w", doErr)
		} else {
			raw, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				lastErr = nil
				break
			}
			hint := ""
			if resp.StatusCode == 405 {
				hint = "\n排查: 405 表示路径存在但 POST 不被允许。请确认地址填到了 /tts 接口（如 http://127.0.0.1:9966/tts），而非仅填端口号。"
			}
			lastErr = fmt.Errorf("ChatTTS 返回 %d: %s%s", resp.StatusCode, truncateStr(string(raw), 200), hint)
			// 4xx 不重试，5xx 重试
			if resp.StatusCode < 500 {
				break
			}
		}
		if attempt < 3 {
			wait := time.Duration(5*attempt*attempt) * time.Second // 5s, 20s
			time.Sleep(wait)
		}
	}
	if lastErr != nil {
		return lastErr
	}
	// 解析 JSON 响应
	var r struct {
		Code       int    `json:"code"`
		Msg        string `json:"msg"`
		AudioFiles []struct {
			Filename string `json:"filename"`
			URL      string `json:"url"`
		} `json:"audio_files"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("ChatTTS 响应解析失败: %w\n原始响应: %s", err, string(raw))
	}
	if r.Code != 0 || len(r.AudioFiles) == 0 {
		return fmt.Errorf("ChatTTS 合成失败 code=%d msg=%s\n原始响应: %s", r.Code, r.Msg, string(raw))
	}
	// 从 url 下载音频
	audioURL := r.AudioFiles[0].URL
	if audioURL == "" {
		return fmt.Errorf("ChatTTS 响应中 audio_files[0].url 为空")
	}
	audioReq, err := http.NewRequest(http.MethodGet, audioURL, nil)
	if err != nil {
		return fmt.Errorf("构造音频下载请求失败: %w", err)
	}
	audioResp, err := cli.Do(audioReq)
	if err != nil {
		return fmt.Errorf("下载音频文件失败: %w", err)
	}
	defer audioResp.Body.Close()
	if audioResp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载音频文件返回 %d", audioResp.StatusCode)
	}
	data, err := io.ReadAll(audioResp.Body)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("下载的音频文件为空")
	}
	return os.WriteFile(outPath, data, 0644)
}

// truncateStr 截断字符串到 max 字符，超出加省略号
func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// jsonEscape 把字符串转成可安全嵌入 JSON 字符串字面量的形式
func jsonEscape(s string) string {
	var b bytes.Buffer
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		case '\n':
			b.WriteString("\\n")
		case '\r':
			b.WriteString("\\r")
		case '\t':
			b.WriteString("\\t")
		default:
			if r < 0x20 {
				b.WriteString(fmt.Sprintf("\\u%04x", r))
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
