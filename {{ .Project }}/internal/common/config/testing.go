package config

import (
	"fmt"
	"strings"
)

// DevelopmentEnv is the only server.env that may enable auth.testing switches.
const DevelopmentEnv = "dev"

// TestingAllowed reports whether auth.testing bypasses may take effect.
func (c *Config) TestingAllowed() bool { return c.Server.Env == DevelopmentEnv }

// ValidateTesting rejects authentication bypasses outside the dev environment so
// a misconfigured deployment fails at startup instead of silently weakening MFA.
func (c *Config) ValidateTesting() error {
	if c.TestingAllowed() {
		return nil
	}
	testing := c.Auth.Testing
	var enabled []string
	for _, field := range []struct {
		name string
		on   bool
	}{
		{"auth.testing.emailCode", testing.EmailCode},
		{"auth.testing.totpCode", testing.TOTPCode},
		{"auth.testing.emailQueueEndpoint", testing.EmailQueueEndpoint},
		{"auth.testing.skipPointCaptchaAnswer", testing.SkipPointCaptchaAnswer},
		{"auth.testing.skipSliderCaptchaDuration", testing.SkipSliderCaptchaDuration},
		{"email.skipDelivery", c.Email.Enabled && c.Email.SkipDelivery},
	} {
		if field.on {
			enabled = append(enabled, field.name)
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	return fmt.Errorf("%s may only be enabled when server.env is %q (current %q)", strings.Join(enabled, ", "), DevelopmentEnv, c.Server.Env)
}
