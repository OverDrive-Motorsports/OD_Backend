/**
##
## OverDrive 2026
## All Technical rights reserved
##
## registry.go - Builds the list of OAuth providers enabled through the environment.
##
*/

package oauthadapter

import (
	"overdrive/services/auth-service/src/core/ports"
	"strings"
)

// providerFactory builds one provider from the environment. It returns nil when the provider
// is not configured, so a missing provider disables it instead of crashing the service; logf
// says why.
type providerFactory func(getenv func(string) string, logf func(format string, args ...any)) ports.OAuthProvider

// factories lists every supported provider. To add a provider: write <name>.provider.go with a
// constructor (usually NewProvider + a UserInfoMapper), add its ProviderType value to
// resources/schema.prisma and domain/oauth.entity.go, then append a factory here.
var factories = []providerFactory{
	func(getenv func(string) string, logf func(format string, args ...any)) ports.OAuthProvider {
		values, ok := requireAll(getenv, logf, "google", "GOOGLE_OAUTH_CLIENT_ID", "GOOGLE_OAUTH_CLIENT_SECRET", "GOOGLE_OAUTH_REDIRECT_URL")
		if !ok {
			return nil
		}
		return NewGoogleProvider(values[0], values[1], values[2])
	},
}

// requireAll reads the variables a provider needs. With all of them set it returns their values;
// otherwise it logs why the provider is disabled: none set (not configured), or the names of the
// ones missing, so a half-done configuration is not mistaken for a working one.
func requireAll(getenv func(string) string, logf func(format string, args ...any), provider string, names ...string) ([]string, bool) {
	values := make([]string, len(names))
	var missing []string
	for i, name := range names {
		values[i] = strings.TrimSpace(getenv(name))
		if values[i] == "" {
			missing = append(missing, name)
		}
	}
	switch {
	case len(missing) == len(names):
		logf("oauth provider disabled: %s (%s not set)", provider, strings.Join(names, ", "))
		return nil, false
	case len(missing) > 0:
		logf("oauth provider disabled: %s is missing %s", provider, strings.Join(missing, ", "))
		return nil, false
	}
	return values, true
}

// LoadProviders returns every provider whose configuration is present in the environment, and
// logs each one enabled or disabled.
func LoadProviders(getenv func(string) string, logf func(format string, args ...any)) []ports.OAuthProvider {
	providers := make([]ports.OAuthProvider, 0, len(factories))
	for _, factory := range factories {
		if provider := factory(getenv, logf); provider != nil {
			providers = append(providers, provider)
			logf("oauth provider enabled: %s", provider.ID())
		}
	}
	return providers
}
