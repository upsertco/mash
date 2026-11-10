package preview

import (
	"strings"
	"time"

	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/model"
)

// changeText is what someone did, to follow their name: " added label Bug".
// Connecting words are dim so the values stand out.
func (b *builder) changeText(c model.Change) string {
	d := Dim.Render
	v := CleanLine
	// set, moved and removed are the sentences for a value appearing,
	// changing and going away. Each "%" is a value.
	values := func(from, to string, set, moved, removed string) string {
		switch {
		case from == "":
			return fill(set, to)
		case to == "":
			return fill(removed, from)
		}
		return fill(moved, from, to)
	}

	switch c.Event {
	case model.EventCreated:
		return d(" created it")
	case model.EventLabels:
		var parts []string
		if len(c.Added) > 0 {
			parts = append(parts, d(" added "+plural("label", len(c.Added))+" ")+joinValues(c.Added, ", "))
		}
		if len(c.Removed) > 0 {
			parts = append(parts, d(" removed "+plural("label", len(c.Removed))+" ")+joinValues(c.Removed, ", "))
		}
		return strings.Join(parts, d(" and"))
	case model.EventRelations:
		var parts []string
		if len(c.Added) > 0 {
			parts = append(parts, d(" linked it as ")+joinValues(c.Added, "; "))
		}
		if len(c.Removed) > 0 {
			parts = append(parts, d(" removed links: ")+joinValues(c.Removed, "; "))
		}
		return strings.Join(parts, d(" and"))
	case model.EventPriority:
		from := PriorityStyle(c.FromPriority).Render(priorityName(c.FromPriority))
		to := PriorityStyle(c.ToPriority).Render(priorityName(c.ToPriority))
		switch {
		case c.FromPriority == 0:
			return d(" set the priority to ") + to
		case c.ToPriority == 0:
			return d(" removed the priority")
		}
		return d(" changed the priority from ") + from + d(" to ") + to
	case model.EventAssignee:
		return values(c.From, c.To, " assigned it to %", " reassigned it from % to %", " unassigned %")
	case model.EventEstimate:
		return values(c.From, c.To, " set the estimate to %", " changed the estimate from % to %", " removed the estimate")
	case model.EventDueDate:
		return values(b.day(c.From), b.day(c.To), " set the due date to %", " moved the due date from % to %", " removed the due date")
	case model.EventTeam:
		return values(c.From, c.To, " moved it to team %", " moved it from team % to %", " took it out of team %")
	case model.EventProject:
		return values(c.From, c.To, " added it to project %", " moved it from project % to %", " removed it from project %")
	case model.EventMilestone:
		return values(c.From, c.To, " set the milestone to %", " moved it from milestone % to %", " removed it from milestone %")
	case model.EventCycle:
		return values(c.From, c.To, " added it to %", " moved it from % to %", " removed it from %")
	case model.EventParent:
		return values(c.From, c.To, " made it a sub-issue of %", " moved it from parent % to %", " removed it from parent %")
	case model.EventTitle:
		return d(" renamed it to ") + "“" + v(c.To) + "”"
	case model.EventDescription:
		return d(" edited the description")
	case model.EventAttachments:
		return d(" attached ") + "“" + v(c.To) + "”"
	case model.EventSLA:
		return values(b.moment(c.From), b.moment(c.To), " set the SLA to breach %", " moved the SLA from % to %", " removed the SLA")
	case model.EventArchived:
		switch c.To {
		case "deleted":
			return d(" deleted it")
		case "auto-closed":
			return d(" closed it automatically")
		case "auto-archived":
			return d(" archived it automatically")
		}
		return d(" archived it")
	}
	return d(" changed it")
}

// fill puts each value into the next "%" of sentence: the words dim, the
// values plain.
func fill(sentence string, values ...string) string {
	var sb strings.Builder
	for i, part := range strings.Split(sentence, "%") {
		if i > 0 && i-1 < len(values) {
			sb.WriteString(CleanLine(values[i-1]))
		}
		if part != "" {
			sb.WriteString(Dim.Render(part))
		}
	}
	return sb.String()
}

func joinValues(list []string, sep string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = CleanLine(s)
	}
	return strings.Join(out, Dim.Render(sep))
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func priorityName(p uint8) string {
	switch p {
	case 1:
		return "Urgent"
	case 2:
		return "High"
	case 3:
		return "Medium"
	case 4:
		return "Low"
	}
	return "No priority"
}

// day is a date ("2026-11-12") as "Nov 12", with the year when it isn't
// this one. Anything else comes back as it is.
func (b *builder) day(s string) string {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return s
	}
	if t.Year() != b.in.Now.Year() {
		return t.Format("Jan 2, 2006")
	}
	return t.Format("Jan 2")
}

// moment is an ISO-8601 time as "Nov 12, 1:44 PM" in local time.
func (b *builder) moment(s string) string {
	t, ok := issuesort.ParseISO(s)
	if !ok {
		return s
	}
	t = t.In(b.in.Now.Location())
	if t.Year() != b.in.Now.Year() {
		return t.Format("Jan 2, 2006, 3:04 PM")
	}
	return t.Format("Jan 2, 3:04 PM")
}
