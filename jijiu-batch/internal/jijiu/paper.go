package jijiu

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FlexID holds a JSON scalar that the platform may send either as a number
// or as a string, and marshals it back in the same shape.
type FlexID struct {
	Value  string
	Quoted bool
}

func (f *FlexID) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = FlexID{}
		return nil
	}
	if s[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = FlexID{Value: v, Quoted: true}
		return nil
	}
	*f = FlexID{Value: s}
	return nil
}

func (f FlexID) MarshalJSON() ([]byte, error) {
	if f.Value == "" {
		return []byte("null"), nil
	}
	if !f.Quoted && isJSONNumber(f.Value) {
		return []byte(f.Value), nil
	}
	return json.Marshal(f.Value)
}

func (f FlexID) String() string { return f.Value }

func isJSONNumber(s string) bool {
	if s == "" {
		return false
	}
	digits := 0
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '-' && i == 0:
		case r == '.' || r == 'e' || r == 'E' || r == '+':
		default:
			return false
		}
	}
	return digits > 0
}

// Question is one question of a fetched paper. Only the fields the helper
// uses are decoded; the raw response is kept alongside for the records.
type Question struct {
	ID         FlexID `json:"Id"`
	TypeID     int    `json:"TypeId"`
	Question   string `json:"Question"`
	Answer     string `json:"Answer"`
	TrueAnswer string `json:"TrueAnswer"`
	UserAnswer string `json:"UserAnswer"`
}

// Paper is a fetched theory practice paper.
type Paper struct {
	ID        string
	Questions []Question
}

// PlanItem is one answer to cache and submit.
type PlanItem struct {
	Index       int    `json:"index"`
	ID          FlexID `json:"Id"`
	TypeID      int    `json:"TypeId"`
	Question    string `json:"Question"`
	Answer      string `json:"Answer"`
	OptionCount int    `json:"OptionCount"`
}

// ValidatePaper checks the answer key the server sends with the paper and
// builds the submission plan. A paper with any problem must not be submitted.
func ValidatePaper(paper Paper) ([]PlanItem, []string) {
	var problems []string
	if strings.TrimSpace(paper.ID) == "" {
		problems = append(problems, "试卷 Id 为空")
	}
	if len(paper.Questions) == 0 {
		problems = append(problems, "试卷没有题目")
		return nil, problems
	}

	plan := make([]PlanItem, 0, len(paper.Questions))
	for i, q := range paper.Questions {
		idx := i + 1
		opts := strings.Split(q.Answer, "&")
		ta := strings.ToUpper(strings.TrimSpace(q.TrueAnswer))
		letters := []rune(ta)

		if ta == "" {
			problems = append(problems, fmt.Sprintf("第%d题 TrueAnswer 为空", idx))
		}

		onlyLetters := true
		for _, ch := range letters {
			if ch < 'A' || ch > 'Z' {
				onlyLetters = false
				break
			}
		}
		if ta != "" && !onlyLetters {
			problems = append(problems, fmt.Sprintf("第%d题 TrueAnswer 含非法字符: %q", idx, ta))
		}
		if onlyLetters {
			for _, ch := range letters {
				if int(ch-'A')+1 > len(opts) {
					problems = append(problems, fmt.Sprintf("第%d题 TrueAnswer 越界（仅%d个选项）: %q", idx, len(opts), ta))
					break
				}
			}
			seen := make(map[rune]bool, len(letters))
			dup := false
			for _, ch := range letters {
				if seen[ch] {
					dup = true
					break
				}
				seen[ch] = true
			}
			if dup {
				problems = append(problems, fmt.Sprintf("第%d题 TrueAnswer 有重复字母: %q", idx, ta))
			}
		}

		plan = append(plan, PlanItem{
			Index:       idx,
			ID:          q.ID,
			TypeID:      q.TypeID,
			Question:    q.Question,
			Answer:      ta,
			OptionCount: len(opts),
		})
	}
	return plan, problems
}

// SummarizeProblems joins the first few validation problems for a one-line
// status message.
func SummarizeProblems(problems []string, max int) string {
	if len(problems) == 0 {
		return ""
	}
	if max <= 0 || max > len(problems) {
		max = len(problems)
	}
	s := strings.Join(problems[:max], "；")
	if len(problems) > max {
		s += fmt.Sprintf("…（共 %d 项）", len(problems))
	}
	return s
}
