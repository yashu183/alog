package effects

import (
	"encoding/json"
	"testing"
)

func TestClassify(t *testing.T) {
	cmd := func(c string) json.RawMessage { b, _ := json.Marshal(map[string]string{"command": c}); return b }
	cases := []struct {
		tool  string
		input json.RawMessage
		label string // "" = not flagged
	}{
		{"Bash", cmd("git push origin main"), "git push"},
		{"Bash", cmd("git -C sub push --force"), "git push"},
		{"Bash", cmd("go test ./... && git reset --hard HEAD~1"), "git history rewrite"},
		{"Bash", cmd("git commit -m x --amend"), "git history rewrite"},
		{"Shell", cmd("npm publish --access public"), "publish"},
		{"Bash", cmd("gh pr create --fill"), "pull request"},
		{"Bash", cmd("kubectl apply -f k8s/"), "deploy"},
		{"Bash", cmd("terraform destroy -auto-approve"), "deploy"},
		{"Bash", cmd("aws s3 cp build/ s3://bucket --recursive"), "cloud write"},
		{"Bash", cmd(`psql $DB -c "DELETE FROM users WHERE id=1"`), "database write"},
		{"Bash", cmd("npx prisma migrate deploy"), "database write"},
		{"Bash", cmd(`curl -X POST https://api.example.com/x -d '{}'`), "remote write"},
		{"Bash", cmd("rm -rf ~/.cache/thing"), "delete outside project"},
		{"Bash", cmd("brew install jq"), "system install"},
		{"mcp__linear__create_issue", json.RawMessage(`{}`), "external tool"},
		{"MCP:send_message", json.RawMessage(`{}`), "external tool"},
		// Not flagged: stays inside the project, or only reads.
		{"Bash", cmd("go test ./..."), ""},
		{"Bash", cmd("git status && git diff"), ""},
		{"Bash", cmd("git commit -m 'add tests'"), ""},
		{"Bash", cmd("rm -rf build/ node_modules"), ""},
		{"Bash", cmd("curl -s https://example.com/docs"), ""},
		{"Bash", cmd("psql $DB -c 'select count(*) from users'"), ""},
		{"Edit", json.RawMessage(`{"file_path":"/etc/hosts"}`), ""},
		{"mcp__alog__log_decision", json.RawMessage(`{}`), ""},
	}
	for _, c := range cases {
		e, ok := Classify(c.tool, c.input)
		got := ""
		if ok {
			got = e.Label
		}
		if got != c.label {
			t.Errorf("Classify(%s, %s) = %q, want %q", c.tool, c.input, got, c.label)
		}
	}
}
