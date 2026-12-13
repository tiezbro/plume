# Plume Native UI (`ui` Fenced Block) & Follow-up Syntax Guide

Use a fenced code block tagged `ui` to render interactive native desktop controls directly inside top-level assistant replies.

## 1. Layout Components (8)
- `<Card title="..." subtitle="...">...</Card>`: Framed surface container.
- `<Stack gap="8">...</Stack>`: Vertical flex layout.
- `<Row gap="8" justify="start|center|end|between" nowrap="false">...</Row>`: Horizontal wrapping layout.
- `<Grid cols="2" gap="10">...</Grid>`: Equal-width multi-column grid (1–6 cols).
- `<Tabs id="t1" default="a"><Tab id="a" label="Overview">...</Tab></Tabs>`: Switchable tab panel.
- `<Each items='["A","B"]' as="item" index="idx">...</Each>`: Repeat template over an array.
- `<Divider label="Optional" />`: Horizontal separator line.

## 2. Display Components (6)
- `<Text size="xs|sm|md|lg" tone="default|muted|accent|success|warning|danger" bold="false" mono="false">...</Text>`
- `<Heading level="1|2|3">...</Heading>`
- `<Stat label="Latency" value="42" unit="ms" delta="-5ms" tone="success" />`
- `<Badge label="Ready" tone="neutral|info|success|warning|danger" dot="true" />`
- `<Callout title="Note" tone="info|success|warning|danger">...</Callout>`
- `<Progress label="Build" value="75" max="100" tone="accent|success|warning|danger" />`

## 3. Data Components (2)
- `<Table title="..." columns='["Name","Value"]' rows='[["Go",120]]' compact="false" />`
  - Columns also accept objects: `{"key":"k","label":"Title","align":"left|center|right","numeric":true}`.
- `<Chart kind="bar|line|area|pie" title="..." x="day" y="reqs" unit="k" data='[{"day":"Mon","reqs":12}]' />`
  - Multi-series charts accept `y='["s1","s2"]'` (max 6 series).

## 4. Form & Action Components (6)
- `<Input name="env" label="Environment" placeholder="..." default="staging" />`
- `<Select name="region" label="Region" options='["ap-east","us-west"]' default="ap-east" />`
- `<Choice name="mode" label="Mode" options='["canary","full"]' multiple="false" default="canary" />`
- `<Toggle name="dryrun" label="Dry run" default="true" />`
- `<Slider name="ratio" label="Rollout" min="0" max="100" step="10" default="20" unit="%" />`
- `<Button id="go" send="Deploy to {env} ({region}) at {ratio}%" primary="true">Deploy</Button>`
  - Clicking a button sends the interpolated text as the visible user reply and attaches `<interface-values>{...}</interface-values>` for the model.
  - After sending, the button turns into "Sent" and stays locked until any form value changes.

## 5. Safe Expressions & Hard Limits (No Script / No HTML)
- Allowed expressions inside `{...}`: field paths (`a.b[0]`), arithmetic (`+ - * /`), comparisons (`== != < <= > >=`), logical (`&& || !`), ternary (`c ? a : b`), and pure helpers (`len`, `sum`, `min`, `max`, `round`, `abs`, `upper`, `lower`).
- Never emit raw HTML tags, `<script>`, `onclick`, or arbitrary functions.
- Hard limits (exceeding any limit falls back the entire block to source code without truncation):
  - `Each`: max **200** items
  - Total expanded nodes: max **4000** nodes
  - `Table`: max **500** rows × **30** columns
  - `Chart`: max **500** points × **6** series

## 6. Follow-up Suggestion Directive (`:followup[...]`)
- On the very last line of a top-level completed reply (only when NOT ending with a tool call), you may optionally emit one concise next-step prompt:
  `:followup[Run the full test suite and summarize the diff]`
- The directive is hidden from the rendered reply and displayed as a ghost Tab-to-fill suggestion in the composer when empty.
