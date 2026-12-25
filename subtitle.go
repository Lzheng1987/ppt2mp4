package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SubEntry 字幕条目
type SubEntry struct {
	Index   int
	StartMs int64
	EndMs   int64
	Text    string
}

// maxSubRunes 单条字幕最大字符数。超过则按语义断点拆分轮播，确保单行显示。
const maxSubRunes = 18

// buildSubtitles 根据每张幻灯片的备注与"片段实际时长"生成字幕条目。
// 长文本会被拆成不超过 maxSubRunes 的短片段轮播，每条字幕单行显示。
// segDurations 为每个片段的实际时长（秒）。
func buildSubtitles(slides []SlideInfo, segDurations []float64) []SubEntry {
	var entries []SubEntry
	var cursor int64

	for i, s := range slides {
		if i >= len(segDurations) {
			break
		}
		durMs := int64(segDurations[i] * 1000)
		notes := strings.TrimSpace(s.Notes)
		if notes == "" || durMs <= 0 {
			cursor += durMs
			continue
		}
		// 拆成句子，再按字符数上限拆成轮播片段
		sentences := splitSentences(notes)
		var pieces []string
		for _, sen := range sentences {
			pieces = append(pieces, splitToPieces(sen, maxSubRunes)...)
		}
		if len(pieces) == 0 {
			cursor += durMs
			continue
		}
		// 按字符数加权分配时长
		totalRune := 0
		for _, p := range pieces {
			totalRune += utf8.RuneCountInString(p)
		}
		if totalRune == 0 {
			totalRune = 1
		}
		segStart := cursor
		segEnd := cursor + durMs
		for _, p := range pieces {
			rc := utf8.RuneCountInString(p)
			segDur := durMs * int64(rc) / int64(totalRune)
			sStart := segStart
			sEnd := segStart + segDur
			if sEnd > segEnd {
				sEnd = segEnd
			}
			if sEnd <= sStart {
				sEnd = sStart + 1
			}
			entries = append(entries, SubEntry{
				Index:   len(entries) + 1,
				StartMs: sStart,
				EndMs:   sEnd,
				Text:    p,
			})
			segStart = sEnd
		}
		cursor += durMs
	}
	return entries
}

// splitToPieces 把一个句子拆成不超过 maxLen 字符的片段。
// 优先在逗号/顿号/空格等次级断点拆分；找不到断点则硬切。
func splitToPieces(s string, maxLen int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if utf8.RuneCountInString(s) <= maxLen {
		return []string{s}
	}
	var pieces []string
	runes := []rune(s)
	for len(runes) > 0 {
		end := maxLen
		if end > len(runes) {
			end = len(runes)
		}
		if len(runes) > end {
			// 在 [end/2, end] 范围内找最后一个断点
			breakPoint := -1
			for i := end; i >= end/2; i-- {
				if isBreakPoint(runes[i-1]) {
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

// isBreakPoint 判断字符是否适合作为拆分点
func isBreakPoint(r rune) bool {
	switch r {
	case '，', '、', '；', ',', ';', ' ', '　', '\t':
		return true
	}
	return false
}

// splitSentences 把备注文本按标点切分为短句，并去掉所有标点符号。
// 切分标点包括中文，。！？和英文 ,.!? 以及换行、分号。
// 切分后的片段为纯文本，不含任何标点。
func splitSentences(text string) []string {
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	// 先按换行和标点统一切分（标点本身作为分隔符，不保留）
	fields := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '\n', '，', '。', '！', '？', ',', '.', '!', '?', ';', '；', '、':
			return true
		}
		return false
	})
	// 去除每段首尾空白，过滤空串
	var out []string
	for _, f := range fields {
		s := strings.TrimSpace(f)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// writeSRT 把字幕条目写成 SRT 文件内容
func writeSRT(entries []SubEntry) string {
	var sb strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&sb, "%d\n", e.Index)
		fmt.Fprintf(&sb, "%s --> %s\n", formatSrtTime(e.StartMs), formatSrtTime(e.EndMs))
		sb.WriteString(e.Text)
		sb.WriteString("\n\n")
	}
	return sb.String()
}

// formatSrtTime 把毫秒格式化为 HH:MM:SS,mmm
func formatSrtTime(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	h := ms / 3600000
	ms -= h * 3600000
	m := ms / 60000
	ms -= m * 60000
	s := ms / 1000
	ms -= s * 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}
