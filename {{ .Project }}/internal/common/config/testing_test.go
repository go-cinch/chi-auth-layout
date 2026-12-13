package config

import (
	"strings"
	"testing"
)

func TestValidateTesting(t *testing.T) {
	switches := map[string]func(*Config){
		"emailCode":                 func(c *Config) { c.Auth.Testing.EmailCode = true },
		"totpCode":                  func(c *Config) { c.Auth.Testing.TOTPCode = true },
		"emailQueueEndpoint":        func(c *Config) { c.Auth.Testing.EmailQueueEndpoint = true },
		"skipPointCaptchaAnswer":    func(c *Config) { c.Auth.Testing.SkipPointCaptchaAnswer = true },
		"skipSliderCaptchaDuration": func(c *Config) { c.Auth.Testing.SkipSliderCaptchaDuration = true },
	}
	for name, enable := range switches {
		t.Run(name, func(t *testing.T) {
			cfg := &Config{}
			cfg.Server.Env = "dev"
			enable(cfg)
			if err := cfg.ValidateTesting(); err != nil || !cfg.TestingAllowed() {
				t.Fatalf("dev rejected %s: %v", name, err)
			}
			for _, env := range []string{"prod", "staging", "Dev", ""} {
				cfg.Server.Env = env
				err := cfg.ValidateTesting()
				if err == nil || !strings.Contains(err.Error(), "auth.testing."+name) || cfg.TestingAllowed() {
					t.Fatalf("env %q accepted %s: %v", env, name, err)
				}
			}
		})
	}
	cfg := &Config{}
	cfg.Server.Env = "prod"
	if err := cfg.ValidateTesting(); err != nil {
		t.Fatalf("disabled switches rejected: %v", err)
	}
	cfg.Email.Enabled = true
	cfg.Email.SkipDelivery = true
	if err := cfg.ValidateTesting(); err == nil || !strings.Contains(err.Error(), "email.skipDelivery") {
		t.Fatalf("prod accepted email.skipDelivery: %v", err)
	}
	cfg.Server.Env = "dev"
	if err := cfg.ValidateTesting(); err != nil {
		t.Fatalf("dev rejected email.skipDelivery: %v", err)
	}
}
