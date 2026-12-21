---
name: alog-memory
description: Load this before answering whenever the user is working toward a decision - asks which option to pick (X vs Y, "should I" or anything on similar lines), wants to discuss, explore or plan an approach or architecture, brainstorms, designs, states or changes a decision ("I want to go with…", "let's use…" or anything on similar lines), or shapes a draft over several turns. "Let's have a chat about…" a topic to explore counts. Always load it when the user picks or says "Checkpoint" (an answer to "alog: save a checkpoint?"), mentions a checkpoint, or the chat starts with "Context from alog" or holds an alog chat key. The user never asks for it by name. Don't load it for a single quick fact, a one-off task like a translation, or a plain code fix. It asks "alog: save a checkpoint?" (Checkpoint / Skip) after replies that moved something, and saves to the user's local alog memory graph only when they pick Checkpoint.
---

# alog memory (manual mode)

alog is the user's memory graph, kept on their machine: spaces → graphs (one per idea or feature) → points. Nothing is saved unless the user says so. The user never has to say "use alog" or start a graph: you offer, they answer.

## Offer a checkpoint

At the end of any reply that moved something saveable, offer it as a choice the user can click:

- **If you have a tool that shows the user clickable choices** (in Claude's chat apps it's the one that asks the user a question with options, e.g. `ask_user_input`), call it as the last thing in the reply, exactly as Claude Code asks it: question "alog: save a checkpoint?" (with the header "alog" if the tool takes one), two options in this order, "Checkpoint" then "Skip", single choice, no other options and no extra text in the question.
- **Only if you have no such tool**, end the reply with this line, exactly:

**alog: Checkpoint · Skip**

Something moved when:
- a decision was made, changed or dropped,
- you laid out two or more options or a proposal,
- an open question was raised or answered,
- the user detoured to learn about another topic (a side topic).

Don't offer when nothing moved: small talk, a clarification, a reply that repeats what's already saved. Offer once per reply.

In Claude Code (the terminal or Desktop's Code tab), follow alog's session instructions instead: offer with the AskUserQuestion tool (header "alog", question "alog: save a checkpoint?", options "Checkpoint" / "Skip"), not the text line.

Save only if the user answers "checkpoint" (or "yes", "save it"). Anything else, including just carrying on, is a skip. If the user says "checkpoint" on their own, save at once.

## Saving

- **The chat has a key** (it started with "Context from alog", or an earlier checkpoint gave one): call `checkpoint` with that key and `base` set to the current point's id.
- **No key yet:** call `checkpoint` with no key and `graph` set to a short name for the idea. alog starts the graph and returns this chat's key. Use that key from then on. Don't call `spaces` or `new_graph` for this, and don't ask the user where to save it.
- **Never invent, guess or search for a key.**

Send only what changed since the current point:
- `add`: decisions newly made (topic, choice, why, rejected options). Set `by` to "agent" for your own proposal the user hasn't confirmed.
- `modify`: a decision that changed, by its id, with only the changed fields.
- `remove`: ids of decisions the user dropped. A decision you don't mention is kept.
- `add_questions`, `modify_questions`, `resolve_questions`: open questions. A question is never a decision.

Special cases:
- **Alternative:** only when the user explicitly says "keep this as an alternative": add `intent: "alternative"`. Never infer it. Any other change, however big, is a plain change.
- **Side topic:** a detour to learn something that isn't a decision here: `intent: "aside"` with a title and summary only.
- **Options:** two or more options the user wants saved before choosing: send `options` alone (each with a title, summary and its changes). When they pick one, send `pick` with its id.

After saving, tell the user in one short line what alog did, in its words.

## Rules

- **Never attribute your own proposal to the user.** It's the user's decision only when they stated it or explicitly accepted it.
- **Never invent reasons.** Record a "why" only when someone actually gave one.
- If alog says the chat's point moved on, call `context` and send the change again against the current point.
- If the user wants to go back to an earlier point, call `branch_from`.
- If a tool says this chat is behind, or its branch is parked or abandoned, stop saving here and tell the user what alog said.
