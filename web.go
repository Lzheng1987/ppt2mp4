package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

//go:embed web.html
var webHTML []byte

// configPath 配置文件持久化路径（exe 同目录 config.json）
func configPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "config.json"
	}
	return filepath.Join(filepath.Dir(exe), "config.json")
}

// WebServer 提供 Web 界面与 API
type WebServer struct {
	mu sync.Mutex
	// 任务状态
	state    string // idle | running | done | failed
	output   string
	logs     []logEntry
	lastErr  string
	// 批量进度
	batchTotal int
	batchIndex int
	batchName  string
}

type logEntry struct {
	Text string `json:"text"`
	Cls  string `json:"cls,omitempty"`
}

func NewWebServer() *WebServer {
	return &WebServer{state: "idle"}
}

func (s *WebServer) addLog(text, cls string) {
	s.mu.Lock()
	s.logs = append(s.logs, logEntry{Text: text, Cls: cls})
	s.mu.Unlock()
}

func (s *WebServer) logger(format string, args ...interface{}) {
	s.addLog(fmt.Sprintf(format, args...), "")
}

// Start 启动 HTTP 服务
func (s *WebServer) Start(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/run", s.handleRun)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/download", s.handleDownload)
	mux.HandleFunc("/api/browse", s.handleBrowse)
	return http.ListenAndServe(addr, mux)
}

func (s *WebServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(webHTML)
}

// WebConfig 前端提交的配置结构
type WebConfig struct {
	Input         string    `json:"input"`
	Output        string    `json:"output"`
	Width         int       `json:"width"`
	FPS           int       `json:"fps"`
	SlideDuration float64   `json:"slideDuration"`
	NoSubtitle    bool      `json:"noSubtitle"`
	BGM           string    `json:"bgm"`
	BGMVolume     float64   `json:"bgmVolume"`
	TTS           TTSConfig `json:"tts"`
}

func (s *WebServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		data, err := os.ReadFile(configPath())
		if err != nil {
			w.WriteHeader(200)
			w.Write([]byte("{}"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
		return
	}
	if r.Method == http.MethodPost {
		var cfg WebConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeJSON(w, 400, map[string]interface{}{"ok": false, "error": err.Error()})
			return
		}
		data, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(configPath(), data, 0644); err != nil {
			writeJSON(w, 500, map[string]interface{}{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true})
		return
	}
	w.WriteHeader(405)
}

// browseItem 目录浏览条目
type browseItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

// handleBrowse 浏览目录：返回指定目录下的子目录与 ppt/pptx 文件。
// 参数 dir：要浏览的目录，为空时返回驱动器列表（Windows）或根目录。
func (s *WebServer) handleBrowse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	dir := r.URL.Query().Get("dir")
	var items []browseItem

	if dir == "" {
		// 返回驱动器列表（Windows）或根目录
		if drives, err := listDrives(); err == nil && len(drives) > 0 {
			for _, d := range drives {
				items = append(items, browseItem{Name: d, Path: d, Dir: true})
			}
		} else {
			items = []browseItem{{Name: "/", Path: "/", Dir: true}}
		}
		writeJSON(w, 200, map[string]interface{}{"items": items, "current": ""})
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		writeJSON(w, 400, map[string]interface{}{"error": err.Error()})
		return
	}
	// 父目录
	parent := filepath.Dir(dir)
	items = append(items, browseItem{Name: "..", Path: parent, Dir: true})
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			items = append(items, browseItem{Name: e.Name(), Path: full, Dir: true})
		} else {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".ppt" || ext == ".pptx" {
				items = append(items, browseItem{Name: e.Name(), Path: full, Dir: false})
			}
		}
	}
	// 目录在前，再按名称排序
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Dir != items[j].Dir {
			return items[i].Dir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	writeJSON(w, 200, map[string]interface{}{"items": items, "current": dir})
}

// listDrives 枚举 Windows 驱动器
func listDrives() ([]string, error) {
	// 简单枚举 A-Z
	var drives []string
	for c := 'A'; c <= 'Z'; c++ {
		p := string(c) + `:\`
		if _, err := os.Stat(p); err == nil {
			drives = append(drives, p)
		}
	}
	return drives, nil
}

func (s *WebServer) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	s.mu.Lock()
	if s.state == "running" {
		s.mu.Unlock()
		writeJSON(w, 409, map[string]interface{}{"ok": false, "error": "已有任务正在运行"})
		return
	}
	s.state = "running"
	s.logs = nil
	s.output = ""
	s.lastErr = ""
	s.batchTotal = 0
	s.batchIndex = 0
	s.batchName = ""
	s.mu.Unlock()

	var cfg WebConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		s.failTask("解析配置失败: " + err.Error())
		writeJSON(w, 400, map[string]interface{}{"ok": false, "error": err.Error()})
		return
	}

	// 默认值
	if cfg.Width == 0 {
		cfg.Width = 1920
	}
	if cfg.FPS == 0 {
		cfg.FPS = 30
	}
	if cfg.SlideDuration == 0 {
		cfg.SlideDuration = 5
	}

	go s.runTask(cfg)
	writeJSON(w, 200, map[string]interface{}{"ok": true})
}

// collectPPTFiles 收集目录下所有 ppt/pptx 文件（不递归）
func collectPPTFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".ppt" || ext == ".pptx" {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	return files, nil
}

func (s *WebServer) runTask(cfg WebConfig) {
	// 判断是目录还是文件
	info, err := os.Stat(cfg.Input)
	if err != nil {
		s.failTask("输入路径不存在: " + err.Error())
		return
	}

	var inputs []string
	if info.IsDir() {
		files, err := collectPPTFiles(cfg.Input)
		if err != nil {
			s.failTask("扫描目录失败: " + err.Error())
			return
		}
		if len(files) == 0 {
			s.failTask("目录下没有 ppt/pptx 文件")
			return
		}
		inputs = files
		s.addLog(fmt.Sprintf("批量模式：共 %d 个 PPT 文件", len(files)), "ok")
	} else {
		inputs = []string{cfg.Input}
	}

	s.mu.Lock()
	s.batchTotal = len(inputs)
	s.mu.Unlock()

	var outputs []string
	for i, input := range inputs {
		s.mu.Lock()
		s.batchIndex = i + 1
		s.batchName = filepath.Base(input)
		s.mu.Unlock()

		base := strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))
		var outPath string
		if cfg.Output != "" {
			outInfo, e := os.Stat(cfg.Output)
			if e == nil && outInfo.IsDir() {
				// 输出是目录：输出到该目录下同名 mp4
				outPath = filepath.Join(cfg.Output, base+".mp4")
			} else if cfg.Output != "" && strings.HasSuffix(strings.ToLower(cfg.Output), ".mp4") && len(inputs) == 1 {
				// 单文件且输出是 .mp4 路径
				outPath = cfg.Output
			} else {
				// 批量模式下输出不是目录，按目录处理（创建之）
				os.MkdirAll(cfg.Output, 0755)
				outPath = filepath.Join(cfg.Output, base+".mp4")
			}
		} else {
			outPath = filepath.Join(filepath.Dir(input), base+".mp4")
		}
		outPath, _ = filepath.Abs(outPath)

		if len(inputs) > 1 {
			s.addLog(fmt.Sprintf("===== [%d/%d] %s =====", i+1, len(inputs), filepath.Base(input)), "ok")
		}

		runCfg := RunConfig{
			Input:         input,
			Output:        outPath,
			Width:         cfg.Width,
			FPS:           cfg.FPS,
			SlideDuration: cfg.SlideDuration,
			NoSubtitle:    cfg.NoSubtitle,
			BGM:           cfg.BGM,
			BGMVolume:     cfg.BGMVolume,
			TTS:           cfg.TTS,
		}
		err := Convert(runCfg, func(format string, args ...interface{}) {
			line := fmt.Sprintf(format, args...)
			s.addLog(line, "")
		})
		if err != nil {
			s.addLog(fmt.Sprintf("失败: %s", err.Error()), "err")
			// 批量模式下继续处理下一个，不中断
			if len(inputs) == 1 {
				s.failTask(err.Error())
				return
			}
			continue
		}
		outputs = append(outputs, outPath)
		s.addLog(fmt.Sprintf("完成: %s", outPath), "ok")
	}

	s.mu.Lock()
	s.state = "done"
	if len(outputs) > 0 {
		s.output = outputs[0] // 下载指向第一个
	}
	s.mu.Unlock()
}

func (s *WebServer) failTask(msg string) {
	s.mu.Lock()
	s.state = "failed"
	s.lastErr = msg
	s.logs = append(s.logs, logEntry{Text: "错误: " + msg, Cls: "err"})
	s.mu.Unlock()
}

func (s *WebServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	resp := map[string]interface{}{
		"state": s.state,
	}
	if s.batchTotal > 0 {
		resp["batchTotal"] = s.batchTotal
		resp["batchIndex"] = s.batchIndex
		resp["batchName"] = s.batchName
	}
	if s.output != "" {
		resp["output"] = s.output
	}
	if s.lastErr != "" {
		resp["error"] = s.lastErr
	}
	logsCopy := make([]logEntry, len(s.logs))
	copy(logsCopy, s.logs)
	s.mu.Unlock()
	resp["logs"] = logsCopy
	writeJSON(w, 200, resp)
}

func (s *WebServer) handleDownload(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := s.output
	s.mu.Unlock()
	if out == "" {
		http.Error(w, "无可用输出文件", 404)
		return
	}
	if _, err := os.Stat(out); err != nil {
		http.Error(w, "文件不存在: "+err.Error(), 404)
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename="+filepath.Base(out))
	http.ServeFile(w, r, out)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
