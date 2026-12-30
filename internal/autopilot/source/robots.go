package source

import (
	"regexp"
	"strings"
)

// robotsAllowed applies the robots.txt rules (RFC 9309) for agent to path.
func robotsAllowed(body, agent, path string) bool {
	type rule struct {
		allow   bool
		pattern string
	}
	var own, wildcard []rule
	var agents []string
	inRules, ownGroup := false, false

	for line := range strings.Lines(body) {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if inRules {
				agents, inRules = nil, false
			}
			agents = append(agents, strings.ToLower(value))
			if strings.EqualFold(value, agent) {
				ownGroup = true
			}
		case "allow", "disallow":
			inRules = true
			if value == "" {
				continue
			}
			r := rule{allow: key == "allow", pattern: value}
			for _, a := range agents {
				switch a {
				case strings.ToLower(agent):
					own = append(own, r)
				case "*":
					wildcard = append(wildcard, r)
				}
			}
		}
	}

	rules := wildcard
	if ownGroup {
		rules = own
	}
	// The longest matching rule wins; allow wins a tie.
	allowed, best := true, -1
	for _, r := range rules {
		if !robotsMatch(r.pattern, path) {
			continue
		}
		if n := len(r.pattern); n > best || (n == best && r.allow) {
			allowed, best = r.allow, n
		}
	}
	return allowed
}

func robotsMatch(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	p := "^" + strings.ReplaceAll(regexp.QuoteMeta(strings.TrimSuffix(pattern, "$")), `\*`, ".*")
	if anchored {
		p += "$"
	}
	re, err := regexp.Compile(p)
	return err == nil && re.MatchString(path)
}
