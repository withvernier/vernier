package vernieruri

import (
	"slices"
	"strconv"
	"strings"
)

// Display serializes a parsed URI with its context selectors, revision and
// presentation options.
func Display(uri ParsedURI) (string, error) {
	return formatURI(uri)
}

// Canonical serializes a resolved address under stable IDs, preserving the
// revision selector and omitting client presentation options.
func Canonical(ref ResourceRef) (string, error) {
	parsed := ParsedURI{Kind: ref.Kind, ObjectID: ref.ObjectID, Revision: ref.Revision}
	if ref.ChannelID != "" {
		if !isHex(ref.ChannelID, 32) || ref.InstanceID != "" || ref.ProjectID != "" || ref.RepositoryID != "" {
			return "", InvalidURI
		}
		parsed.Authority = Authority{Kind: AuthorityChannel, Value: strings.ToLower(ref.ChannelID)}
	} else {
		if !isUUID(ref.InstanceID) || !isUUID(ref.ProjectID) {
			return "", InvalidURI
		}
		parsed.Authority = Authority{Kind: AuthorityInstance, Value: strings.ToLower(ref.InstanceID)}
		parsed.Project = "id/" + strings.ToLower(ref.ProjectID)
		if ref.Kind.isGit() {
			if !isUUID(ref.RepositoryID) {
				return "", InvalidURI
			}
			parsed.Repository = strings.ToLower(ref.RepositoryID)
		} else if ref.RepositoryID != "" {
			return "", InvalidURI
		}
	}
	if ref.Revision.Kind == GitCommit {
		parsed.Revision.Value = strings.ToLower(ref.Revision.Value)
	}
	return formatURI(parsed)
}

// Pinned serializes a resolved ref with an immutable revision. The caller
// confirms availability at the authoritative source before providing it.
func Pinned(ref ResourceRef) (string, error) {
	formatted, err := Canonical(ref)
	if err != nil {
		return "", err
	}
	switch ref.Revision.Kind {
	case GitCommit, SignalRevision, ResultRevision:
		return formatted, nil
	default:
		return "", RevisionUnavailable
	}
}

func formatURI(uri ParsedURI) (string, error) {
	authority, ok := formatAuthority(uri.Authority)
	if !ok {
		return "", InvalidURI
	}
	resource, ok := formatResource(uri)
	if !ok {
		return "", InvalidURI
	}
	var out strings.Builder
	out.WriteString("vernier://")
	out.WriteString(authority)
	if uri.Project != "" {
		out.WriteByte('/')
		out.WriteString(encodePath(strings.Split(uri.Project, "/")))
	}
	out.WriteString("/-/")
	if uri.Repository != "" {
		out.WriteString("repos/")
		out.WriteString(encode(uri.Repository))
		out.WriteByte('/')
	}
	out.WriteString(resource)
	var query []string
	switch uri.Revision.Kind {
	case GitCommit:
		query = append(query, "at="+encode(uri.Revision.Value))
	case GitRef:
		query = append(query, "ref="+encodePath(strings.Split(uri.Revision.Value, "/")))
	}
	if uri.Tier != "" {
		query = append(query, "tier="+encode(uri.Tier))
	}
	if uri.View != "" {
		query = append(query, "view="+encode(uri.View))
	}
	if len(query) != 0 {
		out.WriteByte('?')
		out.WriteString(strings.Join(query, "&"))
	}
	if uri.Fragment != "" {
		out.WriteByte('#')
		key, value, hasValue := strings.Cut(uri.Fragment, "=")
		if hasValue && (key == "chunk" || key == "sym") {
			out.WriteString(key + "=" + encode(value))
		} else {
			out.WriteString(encode(uri.Fragment))
		}
	}
	formatted := out.String()
	parsed, err := Parse(formatted)
	if err != nil || !sameAddress(uri, parsed) {
		return "", InvalidURI
	}
	return formatted, nil
}

func sameAddress(a, b ParsedURI) bool {
	return a.Authority == b.Authority && a.Project == b.Project && a.Repository == b.Repository &&
		a.Kind == b.Kind && a.TaskPrefix == b.TaskPrefix && a.Revision == b.Revision &&
		a.ObjectID.Number == b.ObjectID.Number && a.ObjectID.Key == b.ObjectID.Key &&
		slices.Equal(a.ObjectID.Path, b.ObjectID.Path) &&
		a.Tier == b.Tier && a.View == b.View && a.Fragment == b.Fragment
}

func formatAuthority(authority Authority) (string, bool) {
	switch authority.Kind {
	case AuthoritySelf, AuthorityLocal:
		return string(authority.Kind), true
	case AuthorityInstance:
		return "s-" + authority.Value, true
	case AuthorityChannel:
		return "c-" + authority.Value, true
	case AuthorityDNS:
		if authority.Port != 0 {
			return authority.Value + ":" + strconv.Itoa(int(authority.Port)), true
		}
		return authority.Value, true
	default:
		return "", false
	}
}

func formatResource(uri ParsedURI) (string, bool) {
	id := uri.ObjectID
	switch uri.Kind {
	case Task:
		number := strconv.FormatInt(id.Number, 10)
		if uri.TaskPrefix != "" {
			number = encode(uri.TaskPrefix) + "-" + number
		}
		return "tasks/" + number, true
	case Request, Run, Wave, Letter:
		return string(uri.Kind) + "s/" + strconv.FormatInt(id.Number, 10), true
	case Signal, PublishedResult:
		branch := "signals/"
		if uri.Kind == PublishedResult {
			branch = "results/"
		}
		resource := branch + encode(id.Key)
		if uri.Revision.Kind == SignalRevision || uri.Revision.Kind == ResultRevision {
			resource += "/revisions/" + strconv.FormatInt(uri.Revision.Number, 10)
		}
		return resource, true
	case KnowledgeDocument:
		return "knowledge/sources/" + encode(id.Key) + "/" + encodePath(id.Path), true
	case MemoryEntry:
		return "memory/" + encode(id.Key) + "/" + encodePath(id.Path), true
	case File:
		return "files/" + encodePath(id.Path), true
	case ADR:
		return "adr/" + encode(id.Key), true
	case C4Component:
		return "c4/" + encode(id.Key), true
	case Spec:
		return "specs/" + encode(id.Key), true
	default:
		return "", false
	}
}

func encodePath(parts []string) string {
	var out strings.Builder
	for i, part := range parts {
		if i > 0 {
			out.WriteByte('/')
		}
		out.WriteString(encode(part))
	}
	return out.String()
}

func encode(value string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if isUnreserved(b) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		}
	}
	return out.String()
}
