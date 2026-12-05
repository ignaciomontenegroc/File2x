package cli

import (
	"fmt"
	"io"

	"github.com/ignaciomontenegroc/file2x/internal/apperr"
	"github.com/ignaciomontenegroc/file2x/internal/media"
	"github.com/spf13/cobra"
)

// linkPolicies are the effective, fully resolved values for an invocation.
// Unset flags inherit settings; an explicitly false flag always wins.
type linkPolicies struct {
	Office media.OfficeLinkPolicy `json:"office"`
	EPUB   media.OfficeLinkPolicy `json:"epub"`
	SVG    media.OfficeLinkPolicy `json:"svg"`
}

func hyperlinkDefaults(allow bool) media.OfficeLinkPolicy {
	return media.OfficeLinkPolicy{AllowHTTP: allow, AllowHTTPS: allow, AllowMailto: allow}
}

func allHyperlinks(p media.OfficeLinkPolicy) bool {
	return p.AllowHTTP && p.AllowHTTPS && p.AllowMailto
}
func anyHyperlinks(p media.OfficeLinkPolicy) bool {
	return p.AllowHTTP || p.AllowHTTPS || p.AllowMailto
}

func settingsPolicies(s userSettings) linkPolicies {
	return linkPolicies{Office: s.Office, EPUB: s.EPUB.Hyperlinks, SVG: s.SVG}
}

type policySetting struct {
	Key   string
	Flag  string
	Value *bool
}

func (p *linkPolicies) fields() []policySetting {
	var fields []policySetting
	for _, format := range []struct {
		name   string
		policy *media.OfficeLinkPolicy
	}{
		{"office", &p.Office}, {"epub", &p.EPUB}, {"svg", &p.SVG},
	} {
		for _, scheme := range []struct {
			name  string
			value *bool
		}{
			{"http", &format.policy.AllowHTTP}, {"https", &format.policy.AllowHTTPS}, {"mailto", &format.policy.AllowMailto},
		} {
			fields = append(fields, policySetting{format.name + ".allow-" + scheme.name + "-hyperlinks", format.name + "-allow-" + scheme.name + "-hyperlinks", scheme.value})
		}
	}
	return fields
}

func (p *linkPolicies) bind(command *cobra.Command) {
	for _, field := range p.fields() {
		command.Flags().BoolVar(field.Value, field.Flag, false, "override this passive hyperlink permission for this invocation (true or false); never fetch resources")
	}
}

func (a *App) resolveLinkPolicies(command *cobra.Command, flags linkPolicies, legacyValue bool) (linkPolicies, bool, error) {
	legacyExplicit := command.Flags().Changed("allow-external-hyperlinks")
	if a.initErr != nil {
		return linkPolicies{}, false, apperr.Wrap(apperr.KindDependency, "cannot resolve File2X user directory", a.initErr)
	}
	value, err := a.settings.load()
	if err != nil {
		if !legacyExplicit {
			return linkPolicies{}, false, apperr.Wrap(apperr.KindInvalidInput, "cannot load File2X settings", err)
		}
		// Preserve the original explicit EPUB override recovery behavior. All other
		// permissions start denied when the settings file cannot be read.
		value = defaultSettings()
	}
	resolved := settingsPolicies(value)
	if legacyExplicit {
		resolved.EPUB = hyperlinkDefaults(legacyValue)
	}
	destinations := resolved.fields()
	for i, field := range flags.fields() {
		if command.Flags().Changed(field.Flag) {
			*destinations[i].Value = *field.Value
		}
	}
	return resolved, legacyExplicit, nil
}

func writePolicy(w io.Writer, p linkPolicies) {
	for _, field := range p.fields() {
		_, _ = fmt.Fprintf(w, "%s = %t\n", field.Key, *field.Value)
	}
	_, _ = fmt.Fprintln(w, "External resources and active content: blocked; legacy Office: strict; PDF hyperlinks: engine-controlled (no scheme filter)")
}

func setPolicySetting(s *userSettings, key string, value bool) bool {
	p := settingsPolicies(*s)
	if key == externalHyperlinkSetting {
		p.EPUB = hyperlinkDefaults(value)
	} else {
		found := false
		for _, field := range p.fields() {
			if field.Key == key {
				*field.Value = value
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	s.Office, s.SVG, s.EPUB.Hyperlinks = p.Office, p.SVG, p.EPUB
	s.EPUB.AllowExternalHyperlinks = allHyperlinks(p.EPUB)
	return true
}
