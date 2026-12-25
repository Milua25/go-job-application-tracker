# Autopilot

A command-line tool for one person that finds jobs, scores them against your resume, prepares tailored resumes and helps you apply. It never submits an application.

## Setup

You need Go, Docker and Google Chrome.

1. Copy `.env.example` to `.env` if you don't have one, and fill in:

   | Variable | Needed for |
   |---|---|
   | `DB_*` | every command |
   | `JSEARCH_API_KEY` | `find`, unless you turn JSearch off in `config.yaml` |
   | `ANTHROPIC_API_KEY` | `match` |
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

### `review`

Shows each match, best score first, and asks what to do:

| Answer | Effect |
|---|---|
| `approve` | Opens the application page in Chrome |
| `skip` | Hides the job; `--include-skipped` shows it again |
| `edit` | Opens the resume in `$EDITOR` (or nano), then remakes the PDF |
| `next` | Leaves the job undecided |
| `quit` | Stops |

`--min-score 70` hides lower scores.

On Greenhouse, Lever and Ashby pages it fills in your name, email, phone and links, where the form has those fields. Fields that already contain text are kept. It asks before attaching the resume, because some sites upload a file as soon as it is chosen. Other sites are only opened.

You do the rest: check every field, answer the other questions (including work authorization, salary and demographics), solve any CAPTCHA and submit. Then answer `yes`, and the job is recorded as applied in `job_applications` and `application_status_history`. Any other answer records nothing.

Each application opens in a new Chrome window with a temporary profile, so you are not signed in to anything. The window closes when you answer.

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
| Anthropic, during `match` | Work history, education and skills from your resume, the job posting, and your preferred location from `config.yaml` |
| JSearch, during `find` | Your search words and location |
| The employer's site, during `review` | Your contact details, once they are typed into its page, and the resume if you attach it |

Your name, phone number, email, address and profile links are replaced with placeholders before anything goes to Anthropic, and put back on your computer. Employers, schools and dates are sent. Claude Opus 5.6 requires Anthropic to keep requests for 30 days. If the model declines a request, Anthropic may retry it on another Claude model.

Job postings are treated as untrusted text: the model is told to ignore instructions in them, has no tools, and its edits are checked by code.
