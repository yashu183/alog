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

// CodeSeed is the first message of a new Claude Code session continuing a
// repo graph. alog's hooks bind the session to the head when it starts, so it
// needs no key. When the context is too long for a link, the session is asked
// to load it with `alog context`.
func CodeSeed(p Pack) string {
	footer := fmt.Sprintf("\n---\nThis session continues the alog graph %q. alog records each of your turns in it. "+
		"Use only the context above as prior context.\n", p.Graph)
	full := p.Markdown + footer
	if len(full) <= SeedLimit {
		return full
	}
	return fmt.Sprintf("Continue my alog graph %q. First run `alog context` in this folder, "+
		"and use only what it prints as prior context.\n", p.Graph)
}

// ExploreCodeSeed is the first message of a Claude Code session exploring a
// branch of a captured graph. alog's hooks find the chat key in it and record
// every turn on the branch, so Claude is asked not to save with alog's tools
// as well. When the context is too long for a link, Claude loads it with the
// read-only context tool.
func ExploreCodeSeed(p Pack, key string) string {
	footer := fmt.Sprintf("\n---\nThis session explores a new branch of the alog graph %q (space %q). Its chat key is `%s`. "+
		"alog's hooks record each of your turns on that branch with this key, so don't call alog's checkpoint, decide or new_graph tools here. "+
		"Use only the context above as prior context.\n", p.Graph, p.Space, key)
	full := p.Markdown + footer
	if len(full) <= SeedLimit {
		return full
	}
	return fmt.Sprintf("Explore a new branch of my alog graph %q (space %q). Its chat key is `%s`.\n\n"+
		"First call the alog `context` tool with this key, and use only what it returns as prior context. "+
		"alog's hooks record each of your turns on the branch, so don't call alog's checkpoint, decide or new_graph tools here.\n", p.Graph, p.Space, key)
}

// NewCodeURL opens a new Claude Code session with text prefilled, in folder,
// or with no folder chosen when folder is empty.
func NewCodeURL(text, folder string) string {
	q := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	link := "claude://code/new?q=" + q(text)
	if folder != "" {
		link += "&folder=" + q(folder)
	}
	return link
}
