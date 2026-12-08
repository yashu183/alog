---
name: alog-memory
description: Use in any ideation, planning, product, design or strategy conversation, and whenever the chat starts with "Context from alog" or contains an alog
chat key. Records the user's thinking into their local alog memory graph with the alog MCP tools - checkpoint at resting points, decide when something is settled, branch when they go back to an earlier point.
---

# alog memory

alog is the user's memory graph, kept on their machine: spaces → graphs (one per idea or feature) → nodes (checkpoints and decisions). The alog MCP tools write to it.

## Starting

- **The chat begins with "Context from alog" and a chat key:** this continues a graph. Use only that context as prior context. Pass the key to every alog tool 
call.
- **No key, and the user is starting a new idea:** call `new_graph` (call `spaces` first if the right space is unclear). Use the key it returns from then on.
- **No key, and the user wants to continue an existing graph:** call `open_graph`.
- **Never invent, guess or search for a key.**

## During the conversation

**Call `checkpoint` when the thinking reaches a new resting point:**
- an idea is framed,
- options are explored,
- open questions are listed.

Not after every message. A checkpoint summarises where things stand. Don't repeat decisions in it, and don't checkpoint again if nothing moved.

**Call `decide` when something is newly settled:**
- the user picks an option,
- rules one out,
- commits to a direction,
- or asked you to decide and you did.

Record the decision itself, with the user's own sentence, the reason they gave (if any), and the options rejected. Proposals, brainstorming and what-ifs belong in a checkpoint, not `decide`.

**Rules for decisions:**
- **Don't call `decide` for a decision already in the context that hasn't changed**, even if it's discussed again. Restating it in other words is not a new decision.
- **When a decision changes**, call `decide` with `revises` set to the earlier decision's id. The earlier one stays as history.
- **Never attribute your own proposal to the user.** It's the user's decision only when they stated or explicitly accepted it.
- **Never invent reasons.** Record a "why" only when someone actually gave one.

## Going back

- If the user wants to go back to an earlier point, call `branch_from` with that node. It opens a new chat there, and this chat stops saving. Tell the user to continue in the new chat.

## When a tool says this chat is behind

- Stop saving in this chat. Tell the user to continue in the chat alog opened, or from the graph in `alog web`. Don't look for another key.

## Reading

- Call `context` with the key when you need what the graph remembers for this chat. Use nothing else as prior context for the graph.

How to install it: save it as alog-memory/SKILL.md, zip the folder, and upload the zip in Claude Desktop under Settings → Capabilities → Skills. The alog MCP server must be installed too (alog install claude-desktop, then restart Desktop), or the tools won't exist.

Caveats:
- Argument names: the tool names come from the server, but I only know the argument names key, revises and node from its instructions. Claude reads the real schemas when it calls the tools, so other argument names will still work.
- Loading isn't guaranteed: a skill only loads when Claude judges the chat relevant to its description. For every-chat behaviour, keep one short line in personal preferences as well, such as "In ideation chats, use the alog-memory skill."
- Untested: this file hasn't been tried in Desktop. Check Desktop's MCP log after a chat to confirm the calls happen.
