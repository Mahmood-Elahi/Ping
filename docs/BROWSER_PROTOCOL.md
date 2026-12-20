# Browser subprocess protocol

Go starts `node browser/worker.mjs` lazily from the repository root and owns
the child, the deadlines, source selection, retries and termination. Node
drives Playwright. No listening socket is involved. Frames are UTF-8 JSON
objects separated by LF, including a final LF. A request fits in 1 MiB,
a response in 20 MiB including escaping. A worker accepts one operation at a
time. It may return multiple dispatch events before the single result.
Standard output carries frames only. Standard error carries diagnostics.
Never log a raw request, response, credential, session cookie or rendered HTML.

## Version 1

```json
{"v":1,"id":"12","op":"render","args":{"session":"11","url":"https://example.test/jobs","hosts":["example.test"],"selector":"a.job","scrollSteps":0,"timeoutMs":30000,"maxBytes":3000000,"budget":10}}
{"v":1,"id":"12","type":"dispatch","ordinal":1}
{"v":1,"id":"12","type":"result","ok":true,"actions":1,"requests":1,"status":200,"data":{"html":"<html><head><title>Example</title></head><body><a class=\"job\" href=\"/jobs/42\">Engineer</a></body></html>","finalURL":"https://example.test/jobs"}}
{"v":1,"id":"13","op":"release","args":{"session":"11"}}
{"v":1,"id":"13","type":"result","ok":true,"actions":0,"requests":0,"status":0,"data":{}}
```

* `id` is a fresh correlation key. `session` identifies one source traversal.
  Both are 1–96 ASCII letters, digits, hyphens or underscores. All replies
  echo the request version and ID. The worker reuses Chromium. Each session
  gets an isolated context, page and cookie jar. A restart gets a new session.
* `render` navigates to an HTTPS URL on an approved hostname, waits for the
  configured CSS selector to attach, optionally scrolls 1,600 pixels up to
  three times with 250 ms settling, then returns DOM HTML and final URL.
  No arbitrary JavaScript is accepted. No service worker, image, media or
  font traffic is needed. Go independently checks redirect host and route,
  challenge text, identity selectors, every link, count and terminal condition.
* Positive integer `timeoutMs` is at most 30,000, `maxBytes` at most
  3,000,000 UTF-8 bytes, and `budget` at most 2,500 remaining navigation
  and scroll actions. `scrollSteps` is an integer from zero through three.
  At most two pages and 3 MB per context. Go enforces the configured smaller
  limits and retains action consumption across restarts.
* `dispatch` counts each started HTTP(S) browser request, including
  subresources. Ordinals start at one for each operation. `requests` must
  match their count. `actions` counts navigation and scroll actions.
  `status` is the main document HTTP status or zero when unavailable.
* `release` closes one context after success or failure. EOF closes all
  contexts and the browser.

## Failures and cancellation

```json
{"v":1,"id":"12","type":"result","ok":false,"actions":1,"requests":1,"status":429,"error":{"code":"http","phase":"navigation","retryable":true}}
```

Exactly one of `data` and `error` accompanies boolean `ok`. Error codes include
`invalid_request`, `identity`, `blocked`, `limit`, `http`, `timeout` and `browser`.
Phases identify input, startup, navigation, selector, scroll, document or release.
Only an explicitly retryable transport failure can retain previously validated
partial progress. Selector failure, a page limit, scroll count and successful
rendering alone grant no absence authority. Navigations are never retried inside
Node. Malformed data, wrong IDs, missing results and unexpected exit invalidate
the stream. Go discards that worker.

Go bounds a render exchange at 35 seconds including startup and the release at
five seconds. On timeout or parent cancellation Go closes stdin and interrupts
the child. It force-kills an unresponsive child after two seconds and waits for
exit. Node closes browser resources on SIGINT or SIGTERM.

| Exit | Meaning |
| --- | --- |
| 0 | Clean EOF. Check each operation's own result for success. |
| 1 | Worker or stream failure |
| 2 | Malformed, oversized, unsupported version or unterminated frame |
| 130, 143 | Interrupted or terminated |
| Other nonzero or signal | Abnormal termination, in-flight result untrusted |

## LinkedIn

A separate process receives only the LinkedIn authentication variables in
addition to the ordinary browser environment. It can read those same settings
from the local .env file via Node's built-in parser. Account passwords and
cookies do not appear in frames. Treat a supplied proxy URL as private. Playwright
uses one context per search, optionally an existing Chromium profile. A
challenge, failed authentication or unexpected destination stops acquisition.
The process never submits applications.

* `linkedin_open` takes `session`, `browser` (chromium, firefox or webkit),
  booleans `headless` and `private`, a `proxy` string (empty disables it) and
  `timeoutMs` between 1,000 and 300,000. It authenticates once, validates
  the signed-in indicator and returns an empty data object. The default
  private resource policy allows LinkedIn and its CDN only.
* `linkedin_links` and `linkedin_job` take the open `session` and a LinkedIn
  HTTPS `url` for the search or job view route. They scroll the list or
  expand the description. By default the reply includes `html` and `finalURL`.
  With `extract: true`, Node returns `listing` or `detail` with `finalURL`
  from the same sanitized, bounded 3 MB document.
  Go checks search parameters, offsets and numeric IDs, normalizes fields,
  applies the search limit, deduplicates and persists results.
* Dispatch ordinals, terminal result, release, EOF and exit semantics are
  shared. Login has phase `authentication`. Go allows three page timeouts
  plus five seconds for login, one plus five seconds per page and five
  seconds for release. No LinkedIn operation has absence authority.

## Review worker

`node review/worker.mjs` uses the same version, identifiers, frame reader,
result envelope and cancellation path as the browser worker. Each operation
returns one result with zero requests, actions and status. Dispatch frames
are invalid. Go allows 60 seconds per exchange, 16 MiB per request and
20 MiB per response. Job batches contain at most 256 rows with a soft
2 MiB target. Oversized evidence causes an error instead of truncation.

| Operations | Exchange |
| --- | --- |
| `profile`, `preferences` | Validate the ordered YAML projection or evaluate candidate preferences |
| `priority`, `select` | Group listing hints and select bounded inventory positions |
| `filter`, `diagnostics` | Return one decision per job and combine summaries in registry order |
| `score`, `order` | Return computed fields, then stable positions across batches |
| `brands`, `coverage`, `ranked_csv` | Project mapped coverage, review reports and CSV records |
| `local_open`, `local_exists`, `local_save`, `local_stats` | Use one SQLite connection for a local command and close it on EOF |
| `sheet_jobs`, `publish`, `sheet_reply` | Accumulate dashboard jobs and advance publication after each acknowledgement |

Review, SQLite and Sheets sessions use separate processes. None receive
LinkedIn, Supabase or Google credentials. Sheets requests identify operations
by name. Go supplies the fixed endpoint and authenticates each request.
A protected managed tab returns `protected` before writes. An invalid frame,
lost reply or missing decision aborts the affected operation. Review output
cannot establish terminal evidence or authorize an absence.
