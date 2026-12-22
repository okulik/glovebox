package hostconfig

import "strings"

// AddDomain adds domain to the text of a Squid dstdomain allowlist and returns
// the updated text. A leading dot matches the domain and all its subdomains.
//
// Squid refuses to load a list in which a wildcard follows an entry it already
// covers, so covered entries are dropped and returned in replaced. If an
// existing entry already covers domain, the text is returned unchanged with
// that entry in coveredBy.
func AddDomain(content, domain string) (updated, coveredBy string, replaced []string) {
	domain = strings.ToLower(domain)
	var kept strings.Builder
	for line := range strings.Lines(content) {
		entry, _, _ := strings.Cut(line, "#")
		entry = strings.TrimSpace(entry)
		if entry != "" {
			if covers(strings.ToLower(entry), domain) {
				return content, entry, nil
			}
			if covers(domain, strings.ToLower(entry)) {
				replaced = append(replaced, entry)
				continue
			}
		}
		kept.WriteString(line)
	}
	updated = kept.String()
	if updated != "" && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	return updated + domain + "\n", "", replaced
}

// covers reports whether allowlist entry a matches everything b matches.
func covers(a, b string) bool {
	if a == b {
		return true
	}
	return strings.HasPrefix(a, ".") && strings.HasSuffix("."+b, a)
}
