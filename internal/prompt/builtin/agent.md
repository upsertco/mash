{{- /*
mash's built-in "agent" template: Linear's "copy context for agent" text.
`mash --print-template agent` prints this file.

To change it, save this as templates/agent.md beside your config and edit
it. Anything you delete there (the text at the top, or a layer) comes from
the built-in again, so you can keep only what you change.

Each layer is its own {{define}} block, and {{template}} puts it in place.
List layers write "\n<line>" per item, so an empty list writes nothing.

Saved under another name (templates/mine.md) the text at the top is a new
template, mine. Delete the layers from that file unless you mean to change
them: they would replace agent's too.

`mash --print-config` lists what a template can see, and
`mash show PMS-123` prints it for one issue. `mash check` tries every
template without reading an issue, and says what is wrong with each.
*/ -}}

Work on Linear issue {{.id}}:

Suggested branch name: {{.branch}}

{{template "agent.issue" .}}
{{- range .threads}}

{{template "agent.thread" .}}
{{- end}}

{{- define "agent.issue" -}}
<issue identifier="{{.id}}">
<title>{{.title}}</title>
{{- if .description}}
<description>
{{.description}}
</description>
{{- end}}
<team name="{{.team_name}}"/>
{{- template "agent.labels" .}}
{{- template "agent.relations" .}}
{{- template "agent.sub_issues" .}}
{{- template "agent.attachments" .}}
</issue>
{{- end}}

{{- define "agent.labels"}}{{range .labels}}
<label>{{if .group}}{{.group}} › {{end}}{{.name}}</label>{{end}}{{end}}

{{- define "agent.relations"}}{{if .relations}}
<issue-relations>{{range .relations}}
<{{.type}}>{{range .issues}}
<issue-ref identifier="{{.id}}" title="{{.title}}"/>{{end}}
</{{.type}}>{{end}}
</issue-relations>{{end}}{{end}}

{{- define "agent.sub_issues"}}{{if .sub_issues}}
<sub-issues>{{range .sub_issues}}
<issue-ref identifier="{{.id}}" title="{{.title}}" status="{{.status}}"/>{{end}}
</sub-issues>{{end}}{{end}}

{{- define "agent.attachments"}}{{if .attachments}}
<attachments>{{range .attachments}}
<attachment title="{{.title}}"{{if .subtitle}} subtitle="{{.subtitle}}"{{end}} url="{{.url}}" source="{{.source}}"/>{{end}}
</attachments>{{end}}{{end}}

{{- define "agent.thread" -}}
<comment-thread comment-id="{{.id}}">
{{- if .inline}}{{range .comments}}{{template "agent.comment" .}}{{end}}</comment-thread>
{{- else}}{{range .comments}}
{{template "agent.comment" .}}{{end}}
</comment-thread>
{{- end}}
{{- end}}

{{- define "agent.comment" -}}
<comment author="{{.author}}" created-at="{{.created}}">
{{- if .inline}}{{.body}}{{else}}
{{.body}}
{{end}}</comment>
{{- end -}}
