package brain

import (
	"fmt"
	"net/url"
	"strings"
)

// SeedLimit keeps a seed inside what Claude Desktop accepts in a link
// (roughly 14,000 characters), with room to spare.
const SeedLimit = 12000

// Seed is the first message of a new chat: the context it continues from and
// its chat key. When the context is too long for a link, the seed asks Claude
// to load it with the context tool instead.
func Seed(p Pack, key string) string {
	footer := fmt.Sprintf("\n---\nThis chat continues the alog graph %q (space %q). Its chat key is `%s`. "+
		"Pass this key to the alog tools: `checkpoint` when the thinking moves forward, `decide` when I decide something, "+
		"`branch_from` if I want to go back to an earlier point. Use only the context above as prior context.\n", p.Graph, p.Space, key)
	full := p.Markdown + footer
	if len(full) <= SeedLimit {
		return full
	}
	return fmt.Sprintf("Continue my alog graph %q (space %q). The chat key is `%s`.\n\n"+
		"First call the alog `context` tool with this key, and use only what it returns as prior context. "+
		"Then use `checkpoint`, `decide` and `branch_from` with the same key as we go.\n", p.Graph, p.Space, key)
}

// NewChatURL opens a new Claude Desktop chat with text prefilled. The user
// reviews it and sends it.
func NewChatURL(text string) string {
	return "claude://claude.ai/new?q=" + strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
}
