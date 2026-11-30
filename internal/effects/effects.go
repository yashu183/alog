// Package effects flags tool calls whose effects reach outside the project
// folder (a push, a deploy, a database write…). Rewinding files can't undo
// them, so alog records them and warns before a rewind.
package effects

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Effect is one flagged tool call.
type Effect struct {
	Step   int    `json:"step"`
	Tool   string `json:"tool"`
	Label  string `json:"label"`  // e.g. "git push", "deploy", "external tool"
	Detail string `json:"detail"` // the command or tool name, shortened
}

type rule struct {
	label string
	re    *regexp.Regexp
}

// commandRules match shell commands. Order matters: the first match wins.
var commandRules = []rule{
	{"git push", regexp.MustCompile(`\bgit\s+(?:-\S+(?:\s+[^-\s]\S*)?\s+)*push\b`)},
	{"git history rewrite", regexp.MustCompile(`\bgit\s+(?:reset\s+--hard|rebase|filter-branch|filter-repo|commit\s+[^|;&]*--amend|branch\s+-D|tag\s+-d|stash\s+(?:drop|clear)|clean\s+-[a-z]*f)`)},
	{"publish", regexp.MustCompile(`\b(?:npm|pnpm|yarn)\s+publish\b|\b(?:cargo|gem|poetry|twine|dotnet\s+nuget)\s+(?:publish|push|upload)\b|\bdocker\s+push\b|\bgh\s+release\s+(?:create|upload|delete)\b`)},
	{"pull request", regexp.MustCompile(`\bgh\s+(?:pr|issue)\s+(?:create|merge|close|comment|edit|review)\b`)},
	{"deploy", regexp.MustCompile(`\b(?:kubectl\s+(?:apply|delete|create|replace|patch|scale|rollout)|helm\s+(?:install|upgrade|uninstall|rollback)|terraform\s+(?:apply|destroy|import)|pulumi\s+(?:up|destroy)|vercel\b(?:\s+deploy|\s+--prod)|netlify\s+deploy|fly\s+deploy|flyctl\s+deploy|heroku\s+|firebase\s+deploy|serverless\s+deploy|sls\s+deploy|cdk\s+(?:deploy|destroy)|gcloud\s+\S+\s+(?:deploy|delete|create)|az\s+\S+\s+(?:create|delete|deploy))`)},
	{"cloud write", regexp.MustCompile(`\baws\s+\S+\s+(?:put|delete|create|update|rm|cp|sync|mv|terminate|run-instances|invoke)\b|\bgsutil\s+(?:cp|rm|mv|rsync)\b`)},
	{"database write", regexp.MustCompile(`(?i)\b(?:psql|mysql|sqlite3|mongosh?|redis-cli|cqlsh)\b.*\b(?:insert|update|delete|drop|truncate|alter|create|flushall|flushdb)\b|\b(?:prisma\s+(?:migrate\s+deploy|db\s+push)|rails\s+db:(?:migrate|drop|reset)|alembic\s+upgrade|knex\s+migrate|django-admin\s+migrate|manage\.py\s+migrate)\b`)},
	{"remote write", regexp.MustCompile(`(?i)\bcurl\b.*(?:-X\s*(?:POST|PUT|PATCH|DELETE)\b|--request\s+(?:POST|PUT|PATCH|DELETE)\b|\s(?:-d|--data(?:-\w+)?|-F|--form)\s)|\bwget\b.*--post|\b(?:scp|rsync)\b.*\S+:\S*`)},
	{"delete outside project", regexp.MustCompile(`\brm\s+(?:-[a-zA-Z]+\s+)*(?:~|/|\$HOME)`)},
	{"system install", regexp.MustCompile(`\b(?:sudo|brew\s+(?:install|uninstall|upgrade)|apt(?:-get)?\s+(?:install|remove)|pip\s+install\s+(?:--user|-U)|npm\s+(?:install|i)\s+(?:-g|--global)|go\s+install)\b`)},
	{"message", regexp.MustCompile(`\b(?:sendmail|mail\s+-s|slack-cli|twilio)\b`)},
}

// shellTools name the tools that run shell commands, per agent.
var shellTools = map[string]bool{"bash": true, "shell": true, "run_shell_command": true, "terminal": true, "exec": true}

// Classify flags a tool call, or returns false when it stays within the
// project folder (whose files any snapshot can restore).
func Classify(tool string, input json.RawMessage) (Effect, bool) {
	var m map[string]any
	_ = json.Unmarshal(input, &m)
	lower := strings.ToLower(tool)

	if shellTools[lower] {
		cmd, _ := m["command"].(string)
		if cmd == "" {
			return Effect{}, false
		}
		for _, r := range commandRules {
			if r.re.MatchString(cmd) {
				return Effect{Tool: tool, Label: r.label, Detail: short(cmd)}, true
			}
		}
		return Effect{}, false
	}

	// Tools from MCP servers can do anything: tickets, messages, databases.
	if strings.HasPrefix(lower, "mcp__") || strings.HasPrefix(lower, "mcp:") {
		if strings.HasPrefix(lower, "mcp__alog__") {
			return Effect{}, false // alog's own log_decision
		}
		return Effect{Tool: tool, Label: "external tool", Detail: short(tool)}, true
	}
	return Effect{}, false
}

func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		return strings.ToValidUTF8(s[:120], "") + "…"
	}
	return s
}
