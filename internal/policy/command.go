package policy

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

func Quote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
}

func CommandFromArgs(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	escaped := make([]string, len(args))
	for i, s := range args {
		escaped[i] = Quote(s)
	}
	return strings.Join(escaped, " ")
}

func Command(command string, deny []string) error {
	if strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) {
		return Fail("policy_denied", "command must be nonempty and contain no NUL")
	}
	if len(deny) == 0 {
		return nil
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return Fail("policy_denied", "cannot check command syntax: %v", err)
	}
	var rules [][]string
	for _, rule := range deny {
		if fields := strings.Fields(rule); len(fields) != 0 {
			rules = append(rules, fields)
			if slices.Equal(fields, []string{"rm", "-rf", "/"}) {
				rules = append(rules, []string{"rm", "-fr", "/"})
			}
		}
	}
	var denied string
	syntax.Walk(file, func(n syntax.Node) bool {
		if denied != "" {
			return false
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		words := make([]string, len(call.Args))
		for i, w := range call.Args {
			words[i], _ = literal(w.Parts)
		}
		commandPosition := true
		for i := 0; i < len(words); i++ {
			if commandPosition {
				words[i] = path.Base(words[i])
			}
			for _, rule := range rules {
				if (commandPosition || len(rule) > 1) && len(words)-i >= len(rule) &&
					slices.Equal(words[i:i+len(rule)], rule) {
					denied = strings.Join(rule, " ")
					return false
				}
			}
			// These utilities accept a command after their options.
			if commandPosition && slices.Contains(commandWrappers, words[i]) {
				for i+1 < len(words) && (strings.HasPrefix(words[i+1], "-") || strings.Contains(words[i+1], "=")) {
					i++
				}
			} else {
				commandPosition = false
			}
		}
		return true
	})
	if denied != "" {
		return Fail("policy_denied", "command denied by rule %q", denied)
	}
	return nil
}

var commandWrappers = []string{"command", "exec", "env", "sudo", "nohup", "time"}

func literal(parts []syntax.WordPart) (string, bool) {
	var out strings.Builder
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			word := p.Value
			for len(word) > 0 {
				if word[0] == '\\' && len(word) > 1 {
					word = word[1:]
				}
				out.WriteByte(word[0])
				word = word[1:]
			}
		case *syntax.SglQuoted:
			out.WriteString(p.Value)
		case *syntax.DblQuoted:
			s, ok := literal(p.Parts)
			if !ok {
				return "", false
			}
			out.WriteString(s)
		default:
			return "", false
		}
	}
	return out.String(), true
}
