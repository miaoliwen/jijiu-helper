package jijiu

import (
	"fmt"
	"strings"
)

// Account is one set of credentials for the theory self-test.
type Account struct {
	Username string
	Password string
}

// ParseIssue describes a line of an account list that could not be used.
type ParseIssue struct {
	Line   int // 1-based line number in the input
	Text   string
	Reason string
}

func (p ParseIssue) String() string {
	return fmt.Sprintf("第 %d 行（%s）：%s", p.Line, p.Text, p.Reason)
}

// ParseAccounts reads accounts from text, one per line:
//
//	username,password
//	username<TAB>password
//	username----password
//	username password
//
// Empty lines and lines starting with # or // are ignored. Duplicate
// usernames keep their first occurrence.
func ParseAccounts(text string) ([]Account, []ParseIssue) {
	text = strings.TrimPrefix(text, "\uFEFF")
	var accounts []Account
	var issues []ParseIssue
	seen := make(map[string]bool)

	for i, raw := range strings.Split(text, "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		user, pass, ok := splitAccountLine(line)
		if !ok {
			issues = append(issues, ParseIssue{Line: lineNo, Text: line, Reason: "无法识别分隔符（用逗号、制表符、---- 或空格分隔账号和密码）"})
			continue
		}
		if user == "" {
			issues = append(issues, ParseIssue{Line: lineNo, Text: line, Reason: "账号为空"})
			continue
		}
		if pass == "" {
			issues = append(issues, ParseIssue{Line: lineNo, Text: line, Reason: "密码为空"})
			continue
		}
		if seen[user] {
			issues = append(issues, ParseIssue{Line: lineNo, Text: user, Reason: "账号重复，已跳过"})
			continue
		}
		seen[user] = true
		accounts = append(accounts, Account{Username: user, Password: pass})
	}
	return accounts, issues
}

func splitAccountLine(line string) (user, pass string, ok bool) {
	if u, p, found := splitOnce(line, "\t"); found {
		return u, p, true
	}
	if u, p, found := splitOnce(line, "----"); found {
		return u, p, true
	}
	if u, p, found := splitOnce(line, ",", "，"); found {
		return u, p, true
	}
	fields := strings.Fields(line)
	if len(fields) >= 2 {
		return fields[0], strings.Join(fields[1:], " "), true
	}
	return "", "", false
}

func splitOnce(line string, seps ...string) (string, string, bool) {
	best, bestLen := -1, 0
	for _, sep := range seps {
		if i := strings.Index(line, sep); i >= 0 && (best < 0 || i < best) {
			best, bestLen = i, len(sep)
		}
	}
	if best < 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:best]), strings.TrimSpace(line[best+bestLen:]), true
}
