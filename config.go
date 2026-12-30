package main

import (
	"errors"
	"net/url"
	"os"
	"strings"
)

type config struct {
	Port            string
	DataDir         string
	BaseURL         string // public origin, e.g. https://example.com
	ClientIPHeader  string // header set by the trusted proxy, e.g. Fly-Client-IP
	SetupCode       string // lets the couple create or reset their own password
	TurnstileKey    string
	TurnstileSecret string
	host            string
}

const minSetupCode = 16

func loadConfig() (config, error) {
	c := config{
		Port:            env("PORT", "8080"),
		DataDir:         env("DATA_DIR", "data"),
		BaseURL:         strings.TrimRight(env("BASE_URL", ""), "/"),
		ClientIPHeader:  env("CLIENT_IP_HEADER", ""),
		SetupCode:       env("SETUP_CODE", ""),
		TurnstileKey:    env("TURNSTILE_SITE_KEY", ""),
		TurnstileSecret: env("TURNSTILE_SECRET_KEY", ""),
	}
	if c.BaseURL != "" {
		u, err := url.Parse(c.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" {
			return c, errors.New("BASE_URL must be an origin such as https://example.com")
		}
		c.host = u.Hostname()
	}
	if (c.TurnstileKey == "") != (c.TurnstileSecret == "") {
		return c, errors.New("set both TURNSTILE_SITE_KEY and TURNSTILE_SECRET_KEY, or neither")
	}
	if c.SetupCode != "" && len(c.SetupCode) < minSetupCode {
		return c, errors.New("SETUP_CODE must have at least 16 characters")
	}
	return c, nil
}

func (c config) Production() bool { return strings.HasPrefix(c.BaseURL, "https://") }

func env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}
