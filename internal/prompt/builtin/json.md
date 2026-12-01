{{- /*
mash's built-in "json" template: everything a template can see, as indented
JSON, then a newline. `mash --print-template json` prints this file.

It is what `mash show` and `mash list` print without -t, so it gets an
issue from show and a list (.name, .capped and .issues) from list. To
change what they print, save this as templates/json.md beside your config
and edit it.
*/ -}}

{{json_indent .}}
