# Autopilot Local Bridge (Chrome Extension)

Lets `autopilot review` run **`[f]ill`** and **`[d]raft`** directly inside your **regular Chrome** (including cross-origin ATS iframes) after pressing **`[b]rowser`**, with **zero DevTools (CDP) automation flags**.

## One-time setup (30 seconds)

1. Run `./bin/autopilot review` once so it generates `extensions/autopilot-chrome/token.json` (gitignored).
2. In your regular Chrome, open `chrome://extensions` and turn on **Developer mode** (top right).
3. Click **Load unpacked** and select this folder (`extensions/autopilot-chrome/`).

No popup UI is needed. While `autopilot review` is running, pressing **`f`** or **`d`** after **`b`** fills the active tab in your regular Chrome.

> Resume PDF uploads still require picking the file manually for browser security — Autopilot copies the PDF path to your clipboard (use `Cmd+Shift+G` → `Cmd+V` → Enter) or press **`r`** to reveal it in Finder.
