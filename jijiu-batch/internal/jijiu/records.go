package jijiu

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SafeUsername turns a username into a filename component.
func SafeUsername(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '@', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "account"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

// SaveRecord writes one raw JSON response into dir, named
// <kind>_<username>_<timestamp>.json. An empty dir disables records.
func SaveRecord(dir, kind, username string, raw []byte) (string, error) {
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s_%s_%s.json", kind, SafeUsername(username), time.Now().Format("20060102_150405.000"))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// ResultSummary is one row of the exported JSON summary; it deliberately
// leaves passwords out.
type ResultSummary struct {
	Username   string  `json:"username"`
	RealName   string  `json:"real_name"`
	SchoolName string  `json:"school_name"`
	Status     string  `json:"status"`
	Stage      string  `json:"stage"`
	PaperID    string  `json:"paper_id"`
	Total      int     `json:"total"`
	Score      string  `json:"score"`
	Correct    int     `json:"correct"`
	Wrong      int     `json:"wrong"`
	Message    string  `json:"message"`
	DurationS  float64 `json:"duration_seconds"`
	StartedAt  string  `json:"started_at"`
	FinishedAt string  `json:"finished_at"`
	PaperPath  string  `json:"paper_path,omitempty"`
	ResultPath string  `json:"result_path,omitempty"`
}

// ExportResults writes a batch CSV (Excel-friendly BOM) and a JSON summary
// into dir, returning both paths.
func ExportResults(dir string, results []AccountResult, now time.Time) (csvPath, jsonPath string, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	stamp := now.Format("20060102_150405")
	csvPath = filepath.Join(dir, "batch_"+stamp+".csv")
	jsonPath = filepath.Join(dir, "batch_"+stamp+".json")

	f, err := os.Create(csvPath)
	if err != nil {
		return "", "", err
	}
	if _, err := f.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		f.Close()
		return "", "", err
	}
	w := csv.NewWriter(f)
	header := []string{"序号", "账号", "姓名", "学校", "状态", "试卷", "题数", "得分", "正确", "错误", "说明", "耗时(秒)", "开始时间", "结束时间"}
	if err := w.Write(header); err != nil {
		f.Close()
		return "", "", err
	}
	summaries := make([]ResultSummary, 0, len(results))
	for i, r := range results {
		dur := 0.0
		if !r.FinishedAt.IsZero() && !r.StartedAt.IsZero() {
			dur = r.FinishedAt.Sub(r.StartedAt).Seconds()
		}
		row := []string{
			fmt.Sprintf("%d", i+1), r.Account.Username, r.RealName, r.SchoolName,
			r.Stage.Label(), r.PaperID, fmt.Sprintf("%d", r.Total), r.Score,
			fmt.Sprintf("%d", r.Correct), fmt.Sprintf("%d", r.Wrong), r.Message,
			fmt.Sprintf("%.1f", dur), formatTime(r.StartedAt), formatTime(r.FinishedAt),
		}
		if err := w.Write(row); err != nil {
			f.Close()
			return "", "", err
		}
		summaries = append(summaries, ResultSummary{
			Username: r.Account.Username, RealName: r.RealName, SchoolName: r.SchoolName,
			Status: r.Stage.Label(), Stage: string(r.Stage), PaperID: r.PaperID, Total: r.Total,
			Score: r.Score, Correct: r.Correct, Wrong: r.Wrong, Message: r.Message,
			DurationS: dur, StartedAt: formatTime(r.StartedAt), FinishedAt: formatTime(r.FinishedAt),
			PaperPath: r.PaperPath, ResultPath: r.ResultPath,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return "", "", err
	}
	if err := f.Close(); err != nil {
		return "", "", err
	}

	raw, err := json.MarshalIndent(summaries, "", "  ")
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(jsonPath, raw, 0o644); err != nil {
		return "", "", err
	}
	return csvPath, jsonPath, nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04:05")
}
