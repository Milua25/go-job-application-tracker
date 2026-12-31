# Autopilot

A command-line tool for one person that finds jobs, scores them against your resume, prepares tailored resumes and helps you apply. It never submits an application.

## Setup

You need Go, Docker and Google Chrome.

1. Copy `.env.example` to `.env` if you don't have one, and fill in:

   | Variable | Needed for |
   |---|---|
   | `DB_*` | every command |
   | `JSEARCH_API_KEY` | `find`, unless you turn JSearch off in `config.yaml` |
   | `ADZUNA_APP_ID`, `ADZUNA_APP_KEY` | `find`, only if `sources.adzuna.enabled: true` in `config.yaml` |
   | `OPENAI_API_KEY` | `match` (default `provider: openai`) |
   | `ANTHROPIC_API_KEY` | `match` (only if `provider: anthropic`) |
   | `AUTOPILOT_USER_EMAIL` | `review`: the account that applications are recorded under |
   | `ADMIN_EMAIL`, `ADMIN_PASSWORD`, `JWT_SECRET_KEY`, `SESSION_SECRET`, `CSRF_SECRET` | the API server, which creates that account |

   `openssl rand -hex 32` makes a suitable secret. The admin password needs upper case, lower case, a number and a special character.

2. Start the database, then start the API once. It creates the tables and an account for `ADMIN_EMAIL`. Stop it with Ctrl-C when it says `server listening`.

   ```bash
   docker compose up -d
   go run ./cmd/api
   ```

   Set `AUTOPILOT_USER_EMAIL` to the same address as `ADMIN_EMAIL`, or to any other account you have registered. After an update, `make migrate-up` adds new tables; it always uses port 5432.

3. Save your resume as `resume/master.md`:

   ```markdown
   # Your Name

   Toronto, ON | 416 555 0100 | you@example.com | linkedin.com/in/you

   ## Experience

   ### Senior DevOps Engineer, Example Inc, 2021 to 2025

   - What you did
   ```

   Everything above the first `## ` heading is private and is never sent to the LLM. `review` uses it to fill in forms.

4. Choose your searches, job boards and score threshold in `config.yaml`.

5. Build the program:

   ```bash
   go build -o bin/autopilot ./cmd/autopilot
   ```

Git ignores `.env`, `resume/`, `output/` and `bin/`.

## Commands

Run them from the project folder, or pass `--config /path/to/config.yaml`. Add `-h` to see every option.

Output is colored in a terminal and plain in files and logs. In `match` and `review`, scores at or above `threshold` are green, up to 20 points below are yellow, and the rest are red. Set `NO_COLOR=1` to turn color off.

### `find`

Searches the configured sources and saves new jobs. Running it again does not create duplicates.

### `add`

Adds one job by hand. Use it for sites that don't allow automated access, such as LinkedIn and Indeed.

```bash
./bin/autopilot add https://example.com/jobs/123
./bin/autopilot add --file job.txt
```

If the page can't be read, it asks you to paste the description. Jobs marked "needs description" are not scored until you supply the full text.

### `match`

Scores new jobs from 0 to 100. Jobs at or above `threshold` also get a tailored resume.

```bash
./bin/autopilot match --preview    # show the resume text that would be sent
./bin/autopilot match --limit 3    # score at most three jobs
```

Each tailored resume is saved in `output/` as `.md`, `.pdf` and `.changes.md`. **Read the changes file.** Edits that add a number, name, tool or stronger claim are blocked, but a subtle change of meaning in ordinary words can get through.

A job is scored again only when the posting or `master.md` changes.

### `applications`

Lists recorded job applications from `job_applications` (alias: `apps`) along with a summary of your autopilot pipeline.

```bash
./bin/autopilot applications                    # all recorded applications
./bin/autopilot applications --today            # only applications recorded today
./bin/autopilot applications --daily            # per-day count of recorded applications
./bin/autopilot applications --status Applied   # filter by status (aliases work too, e.g. screen, rejected)
./bin/autopilot applications --limit 10         # show the 10 most recent
```

### `status`

Updates the status of a recorded application (using its 8-character ID from `applications`) and appends an entry to `application_status_history`.

```bash
./bin/autopilot status <id> rejected --note "Automated rejection email"
./bin/autopilot status <id> screen --note "Recruiter call Thu 2pm"
./bin/autopilot status <id> technical --note "System design round"
./bin/autopilot status <id> final
./bin/autopilot status <id> offer
./bin/autopilot status <id> --history   # show full status timeline
```

Valid statuses and shorthand aliases: `Bookmarked` (`bookmark`), `Applied` (`apply`), `Phone Screen` (`screen`, `phone`, `recruiter`, `interview`, `interviewing`), `Technical Interview` (`technical`, `tech`), `Final Interview` (`final`, `onsite`), `Offer`, `Rejected` (`reject`), `Withdrawn` (`withdraw`).

> **Future note (standalone IMAP email sync):** A planned follow-up (`autopilot sync-email`) would connect directly to Gmail over IMAP (`imap.gmail.com:993`) using a Google App Password in `.env` (no Google Cloud OAuth project needed), scan recent emails matching companies in your open `job_applications`, classify rejections / interview invites / offers with `--dry-run` or confirmation, and update `job_applications` + `application_status_history`.

### `prune`

Re-checks saved jobs in `autopilot_jobs` against the current `filter` rules in `config.yaml` and removes the ones that no longer match.

```bash
./bin/autopilot prune --dry-run         # preview what would be removed
./bin/autopilot prune                   # remove non-matching jobs
./bin/autopilot prune --duplicates --dry-run  # preview filter mismatches and duplicates
./bin/autopilot prune --duplicates      # also remove duplicates whose original is saved
./bin/autopilot prune --include-manual  # also check jobs added with "add"
```

Jobs recorded as `applied` are never removed, and manually added jobs (`url`/`file`) are kept unless `--include-manual` is passed.

### `review`

Shows each match, best score first, and asks what to do:

| Answer | Effect |
|---|---|
| `approve` | Offers to generate a tailored resume if none exists yet, then opens the application page in Chrome |
| `skip` | Hides the job; `--include-skipped` shows it again |
| `tailor` | Generates a tailored resume on demand for jobs scored below `threshold` |
| `edit` | Opens the resume in `$EDITOR` (or nano), then remakes the PDF |
| `prev` | Goes back to the previous match in the list |
| `next` | Leaves the job undecided |
| `quit` | Stops |

`--min-score 70` hides lower scores. `--system-browser` opens all approved jobs directly in your default browser instead of automated Chrome. Direct ATS links auto-open immediately on `approve`; for job aggregators and unrecognized sites, Autopilot prompts for an optional direct URL (press Enter to use the saved link, paste a direct ATS link to save it to the job and open it, or type `back` to cancel). While a job is open, you can also press `u` (`url`) to override the link and save it.

On Greenhouse, Lever, Ashby (including embedded cross-origin iframes), Recruitee, Teamtailor, and common ATS portals (Workday, Workable, SmartRecruiters, Rippling, BambooHR, Breezy, iCIMS, Pinpoint, JazzHR, Jobvite), it fills in your name, email, phone, location, links, current company/title, and optional local defaults from `resume/profile.yaml` (work authorization, sponsorship, `willing_to_relocate`, `referral_source`, `salary_expectation`, and `eeo_opt_out` to pick "Prefer not to say" / "Decline to self-identify"). Nothing in `profile.yaml` is ever sent to an LLM. Fields that already contain text are kept. When a resume upload field is available and a tailored PDF exists, it attaches the resume automatically. When `browser.auto_draft: true` (the default), Autopilot then scans for unanswered custom text questions (including cover-letter textareas) and drafts + fills resume-grounded answers automatically, spending 0 tokens if none exist. On multi-step portals where the form appears after clicking "Apply" (including portals that open a new tab) or signing in, type `f` (`fill`) while Chrome is open to fill the newest active tab on demand.

If a site blocks automated Chrome (for example with Cloudflare), type `b` (`browser`) to close that job's tab and reopen the link in your default browser. In default-browser mode, Autopilot copies the tailored PDF path to your clipboard, prints a quick-copy contact card, and offers `r` (`reveal`) to highlight the PDF in Finder, `u` (`url`) to reopen a different link, and `f` (`fill`) / `d` (`draft`) powered by the optional local Chrome extension in `extensions/autopilot-chrome/` (see `extensions/autopilot-chrome/README.md` for the 30-second one-time Load unpacked setup). If the extension isn't connected, `d` falls back to pasting a question and copying the drafted answer to your clipboard.

Autopilot launches one shared Chrome window on the first approved job using the persistent profile configured at `browser.profile_dir` (default `~/.autopilot-chrome`, so Workday/ATS logins stay signed in across runs; set to `""` for a temporary profile). Each job opens in its own tab, which (along with any child tabs it spawned) closes when you answer `yes`, `no`, or `skip`; the shared window closes when `review` exits.

## Run it every day

`find` and `match` never ask questions, so they can be scheduled. The database must be running. `review` is for you to run yourself.

On macOS, save this as `~/Library/LaunchAgents/local.autopilot.plist`, with your own path:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>local.autopilot</string>
  <key>WorkingDirectory</key><string>/path/to/go-job-application-tracker</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>-c</string>
    <string>mkdir -p output; { ./bin/autopilot find; ./bin/autopilot match; } >> output/autopilot.log 2>&amp;1</string>
  </array>
  <key>StartCalendarInterval</key>
  <dict><key>Hour</key><integer>7</integer><key>Minute</key><integer>30</integer></dict>
</dict>
</plist>
```

```bash
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.autopilot.plist   # turn on
launchctl kickstart gui/$(id -u)/local.autopilot                                # run now
launchctl bootout gui/$(id -u)/local.autopilot                                  # turn off
```

If the Mac is asleep at that time, the job runs when it wakes. With cron:

```
30 7 * * * cd /path/to/go-job-application-tracker && mkdir -p output && { ./bin/autopilot find; ./bin/autopilot match; } >> output/autopilot.log 2>&1
```

A command exits with a non-zero code if any part of it failed; the log says which.

## Your data

| Goes to | What |
|---|---|
| OpenAI (default) or Anthropic, during `match` | Work history, education and skills from your resume, the job posting, and your preferred location from `config.yaml` |
| JSearch, during `find` | Your search words and location |
| The employer's site, during `review` | Your contact details, once they are typed into its page, and the resume if you attach it |

Your name, phone number, email, address and profile links are replaced with placeholders before anything goes to the LLM, and put back on your computer. Employers, schools and dates are sent. With OpenAI, requests are sent with `store: false` so responses are not stored server-side. With Anthropic, Claude Opus 5.6 requires Anthropic to keep requests for 30 days, and if the model declines a request, Anthropic may retry it on another Claude model.

Job postings are treated as untrusted text: the model is told to ignore instructions in them, has no tools, and its edits are checked by code.
