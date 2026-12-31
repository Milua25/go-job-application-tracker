// Package settings loads autopilot's config.yaml and environment variables.
package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Milua25/go-job-application-tracker/internal/autopilot/source"
	"github.com/Milua25/go-job-application-tracker/internal/config"
	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

type Settings struct {
	Search  Search  `yaml:"search"`
	Filter  Filter  `yaml:"filter"`
	Sources Sources `yaml:"sources"`
	Match   Match   `yaml:"match"`
	Browser Browser `yaml:"browser"`

	DB            config.DbConfig `yaml:"-"`
	JSearchAPIKey string          `yaml:"-"`
	AdzunaAppID   string          `yaml:"-"`
	AdzunaAppKey  string          `yaml:"-"`

	OpenAIAPIKey    string `yaml:"-"`
	AnthropicAPIKey string `yaml:"-"`

	// UserEmail names the account that applications are recorded for.
	UserEmail string `yaml:"-"`
}

type Browser struct {
	ProfileDir string `yaml:"profile_dir"`
	AutoDraft  bool   `yaml:"auto_draft"`
	BridgePort int    `yaml:"bridge_port"`
}

type Match struct {
	Resume        string `yaml:"resume"`
	Profile       string `yaml:"profile"`
	OutputDir     string `yaml:"output_dir"`
	Provider      string `yaml:"provider"`
	Model         string `yaml:"model"`
	Effort        string `yaml:"effort"`
	Threshold     int    `yaml:"threshold"`
	MaxJobsPerRun int    `yaml:"max_jobs_per_run"`
}

type Search struct {
	Roles         []string `yaml:"roles"`
	Keywords      []string `yaml:"keywords"`
	Location      string   `yaml:"location"`
	IncludeRemote bool     `yaml:"include_remote"`
}

type Filter struct {
	TitleAny          []string `yaml:"title_any"`
	SeniorityAny      []string `yaml:"seniority_any"`
	LocationAny       []string `yaml:"location_any"`
	RemoteLocationAny []string `yaml:"remote_location_any"`
}

type Sources struct {
	JSearch         JSearch  `yaml:"jsearch"`
	Adzuna          Adzuna   `yaml:"adzuna"`
	Remotive        bool     `yaml:"remotive"`
	Himalayas       bool     `yaml:"himalayas"`
	Greenhouse      []string `yaml:"greenhouse"`
	Lever           []string `yaml:"lever"`
	LeverEU         []string `yaml:"lever_eu"`
	Ashby           []string `yaml:"ashby"`
	Workday         []string `yaml:"workday"`
	SmartRecruiters []string `yaml:"smartrecruiters"`
}

type Adzuna struct {
	Enabled        bool   `yaml:"enabled"`
	Country        string `yaml:"country"`
	MaxDaysOld     int    `yaml:"max_days_old"`
	PagesPerSearch int    `yaml:"pages_per_search"`
	ResultsPerPage int    `yaml:"results_per_page"`
}

type JSearch struct {
	Enabled           bool     `yaml:"enabled"`
	Country           string   `yaml:"country"`
	DatePosted        string   `yaml:"date_posted"`
	PagesPerSearch    int      `yaml:"pages_per_search"`
	ExcludePublishers []string `yaml:"exclude_publishers"`
}

// Load reads the YAML file at path and the environment. A .env file next to
// the YAML file is loaded too, so scheduled runs work from any directory;
// variables that are already set win.
func Load(path string) (*Settings, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	envPath := filepath.Join(filepath.Dir(path), ".env")
	if err := godotenv.Load(envPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// The parser's error can quote the offending line, which may hold a secret.
		return nil, fmt.Errorf("could not parse %s", envPath)
	}

	s := Settings{
		Sources: Sources{
			Adzuna: Adzuna{Country: "ca", MaxDaysOld: 7, PagesPerSearch: 1, ResultsPerPage: 25},
		},
		Match: Match{
			Resume: "resume/master.md", Profile: "resume/profile.yaml", OutputDir: "output",
			Effort: "medium", Threshold: 70, MaxJobsPerRun: 20,
		},
		Browser: Browser{
			ProfileDir: "~/.autopilot-chrome",
			AutoDraft:  true,
			BridgePort: 48271,
		},
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	s.Match.Provider = strings.ToLower(strings.TrimSpace(s.Match.Provider))
	if s.Match.Provider == "" {
		if strings.HasPrefix(strings.ToLower(s.Match.Model), "claude-") {
			s.Match.Provider = "anthropic"
		} else {
			s.Match.Provider = "openai"
		}
	}
	if s.Match.Model == "" {
		if s.Match.Provider == "anthropic" {
			s.Match.Model = "claude-opus-5-6"
		} else {
			s.Match.Model = "gpt-5.2-codex"
		}
	}
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	// Paths in the file are relative to the file, not to where the command runs.
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	for _, p := range []*string{&s.Match.Resume, &s.Match.Profile, &s.Match.OutputDir} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(dir, *p)
		}
	}

	// Only the DB_* variables are needed here. config.LoadConfig also demands
	// the API server's JWT, session and admin secrets, which this tool never uses.
	s.DB = config.DbConfig{
		Host:                   env("DB_HOST", "localhost"),
		Port:                   env("DB_PORT", "5432"),
		User:                   env("DB_USER", "user"),
		Password:               env("DB_PASSWORD", "password"),
		Name:                   env("DB_NAME", "dbname"),
		TimeZone:               env("DB_TIMEZONE", "UTC"),
		DefaultTimeoutDuration: 60,
	}
	s.JSearchAPIKey = strings.TrimSpace(os.Getenv("JSEARCH_API_KEY"))
	s.AdzunaAppID = strings.TrimSpace(os.Getenv("ADZUNA_APP_ID"))
	s.AdzunaAppKey = strings.TrimSpace(os.Getenv("ADZUNA_APP_KEY"))
	s.OpenAIAPIKey = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	s.AnthropicAPIKey = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
	s.UserEmail = strings.TrimSpace(os.Getenv("AUTOPILOT_USER_EMAIL"))
	return &s, nil
}

func (s *Settings) validate() error {
	m := s.Match
	if m.Resume == "" || m.OutputDir == "" || m.Model == "" {
		return errors.New("match.resume, match.output_dir and match.model cannot be empty")
	}
	switch m.Provider {
	case "openai":
		if !slices.Contains([]string{"", "none", "minimal", "low", "medium", "high", "xhigh"}, m.Effort) {
			return errors.New("match.effort for openai must be none, minimal, low, medium, high or xhigh")
		}
	case "anthropic":
		if !slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, m.Effort) {
			return errors.New("match.effort for anthropic must be low, medium, high, xhigh or max")
		}
	default:
		return errors.New("match.provider must be openai or anthropic")
	}
	if m.Threshold < 0 || m.Threshold > 100 {
		return errors.New("match.threshold must be between 0 and 100")
	}
	if m.MaxJobsPerRun < 1 {
		return errors.New("match.max_jobs_per_run must be at least 1")
	}
	j := s.Sources.JSearch
	if j.Enabled {
		if len(j.Country) != 2 {
			return errors.New("sources.jsearch.country must be a two-letter country code")
		}
		if !slices.Contains([]string{"all", "today", "3days", "week", "month"}, j.DatePosted) {
			return errors.New("sources.jsearch.date_posted must be all, today, 3days, week or month")
		}
		if j.PagesPerSearch < 1 || j.PagesPerSearch > 20 {
			return errors.New("sources.jsearch.pages_per_search must be between 1 and 20")
		}
	}
	a := s.Sources.Adzuna
	if a.Enabled {
		if len(a.Country) != 2 {
			return errors.New("sources.adzuna.country must be a two-letter country code")
		}
		if a.MaxDaysOld < 0 || a.MaxDaysOld > 365 {
			return errors.New("sources.adzuna.max_days_old must be between 0 and 365")
		}
		if a.PagesPerSearch < 1 || a.PagesPerSearch > 20 {
			return errors.New("sources.adzuna.pages_per_search must be between 1 and 20")
		}
		if a.ResultsPerPage < 1 || a.ResultsPerPage > 50 {
			return errors.New("sources.adzuna.results_per_page must be between 1 and 50")
		}
	}
	for _, b := range s.Sources.Workday {
		if _, _, _, err := source.ParseWorkdayBoard(b); err != nil {
			return err
		}
	}
	if s.Browser.BridgePort < 0 || s.Browser.BridgePort > 65535 {
		return errors.New("browser.bridge_port must be between 0 and 65535")
	}
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
