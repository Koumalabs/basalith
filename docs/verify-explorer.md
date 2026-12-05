# End-to-end verification: database explorer

Run on the development stack (`make dev-stack`, then `basalith console`
rebuilt from HEAD `1bd8b49`, then `6d17751` for the browser steps). Steps 1 to
4 (API side) and 6 can be replayed with `deploy/e2e/explorer.sh`, which goes
through the console's HTTP API (session, then CSRF token), `psql` and
`pg_stat_activity`. The steps or parts marked "in the browser" were run in
headless Chromium driven by playwright-core 1.59.1, with a count of the network
requests.

This is the record of a past run; the page labels are those of the current
console.

Setup: project `verif10` (`basalith project create verif10`), Prisma 7
migration applied from a copy of `deploy/e2e/prisma-app` (`DIRECT_URL` for
`prisma migrate deploy`, `DATABASE_URL` for `app.ts`). Console on
`http://127.0.0.1:7400`, log redirected to a file. All durations are measured by
the script (`date +%s.%N`), with the console and Postgres on the same machine.

## 1. Real schema (Prisma 7)

Expected: the Prisma tables appear, belong to the project's role, and a row
modified through the explorer is read back by the project.

- [x] `GET /db/tables?schema=public` lists `Note`: OK.
- [x] `Note` and `_prisma_migrations` are owned by `verif10` (`pg_tables`): OK.
- [x] `PATCH /db/tables/public/Note/rows` (key `id`), then `SELECT body` as the
  project's role through the pooler: the value read back is identical
  (`modifié par l'explorateur ⚙`): OK.
- [x] In the browser, the `Note` grid shows the modified row (1 cell
  `modifié par l'explorateur ⚙` found): OK.

## 2. Large table (200,000 rows)

Expected: first page in under a second, `totalExact` at `false`.

- [x] `create table big200k as select … generate_series(1,200000)`, primary key, `analyze`.
- [x] `POST /rows/query` (limit 100), three measurements: 0.036 s, 0.024 s,
  0.025 s (the first one after a console restart: 0.032 s). 100 rows, `total`
  200000, `totalExact` false: OK.
- [x] Grid in the browser: "Next" sends a single request
  (`POST …/big200k/rows/query`), the page starts at id 101, footer "Rows
  101–200 of about 200 k". After scrolling, 104 cells rendered (virtualization): OK.

## 3. Unusual types and names

Expected: insert, update and read through the API, read back in SQL, give
identical values.

Table `"Tâble ""x"" y"` (spaces, quotes, accent), column `"col ""q"" é"`,
columns `bytea`, `jsonb`, `text[]`, `text` NULL, `text` `''`.

- [x] Insert with `POST /rows`: `bytea` `\xdeadbeef00ff`, `jsonb` with an accent,
  a quote and a nested `null`, array `{"a b","c\"d",NULL,""}`, NULL, `''`, a value
  with an apostrophe, a quote and an accent. Read back in SQL: identical for each
  (`=` comparisons on the Postgres side): OK.
- [x] Update with `PATCH /rows`: `bytea` `\x00`, `jsonb` `[{"a":1.50},"é\n"]`,
  empty array, and NULL and `''` swapped between two columns. Read back in SQL:
  identical, NULL stays NULL, `''` stays `''`: OK.
- [x] Read with `rows/query`: text identical to `b::text`, `j::text`, `a::text`; `''`
  rendered as an empty string, NULL as `null`: OK.
- [x] `DELETE /rows`: 1 row.
- [x] In the grid, table `verif_null(id, v text)`: ticking the NULL box gives
  `v is null` = t; an empty entry gives `v is null` = f and `v = ''` = t (read back
  in the SQL editor). Anomaly found, then fixed (`6d17751`): the input area of the
  text cells covered the NULL box, which could not be ticked: OK.

## 4. Editor

Expected: `pg_sleep(600)` stops as soon as it is canceled; a syntax error on
line 3 is located and underlined.

- [x] API side: `select pg_sleep(600)` started by curl with `--max-time 2`. Backend
  active at t+1 s (1 row in `pg_stat_activity`). Curl closed at 2.02 s; backend gone
  0.03 s to 0.07 s after the client closed (2.05 s to 2.09 s after the start; limit
  2 s + 5 s of grace): OK. Three runs, same order of magnitude.
- [x] Syntax error: `select 1;\nselect 2;\nselect * frm "Note";` returns
  `line` 3, `column` 10, `position` 30, SQLSTATE 42601, no result: OK.
- [x] "Stop" button on `pg_sleep(600)`: response in 31 ms, message "Query
  stopped.": OK.
- [x] The error on line 3 is marked in the editor: `.x-errline` background on
  line 3 and a located message: OK.
- [x] Editor CSP: CodeMirror styles applied thanks to the nonce, no violation
  when opening or while typing. A single `style-src-attr` violation, when a
  selection is replaced: it is Chrome's native editing, and CodeMirror removes the
  attribute right away. It has no effect and is accepted (`006e5e9`): OK.

## 5. Request count

Rule from the owner: count the `/api/v1` requests (and the `?_rsc=` ones per link)
over 20 s, with the tables page open and no action; expected 0 requests from the
explorer, apart from those the console already makes. Do the same with the editor
open.

- [x] Tables page open, no action, 20 s: 0 `/api` requests: OK. Switching
  Structure, then Indexes, then Data: 0 requests (the sub-tabs stay mounted): OK.
- [x] Editor open, no action, 20 s: 0 `/api` requests: OK. (The console runs on Vite
  and react-router: no `?_rsc=`.)

## 6. Security

Expected: refusal, no effect, no trace in the log.

- [x] `POST /db/query` `SELECT * FROM pg_authid`: `permission denied for table pg_authid`,
  SQLSTATE 42501: OK.
- [x] `\c postgres`: `syntax error at or near "\"` (42601), no database change;
  `select current_database(), current_user` then returns `verif10`, `verif10`: OK.
- [x] `CREATE EXTENSION dblink`: `permission denied to create extension "dblink"` (42501);
  `select dblink(…)`: the function does not exist (42883): OK.
- [x] Console log (stdout and stderr, 130 lines, console started just before): 0
  occurrences (`grep -F`) of the sentinel `SENTINEL_<timestamp>`, of `pg_authid`,
  `dblink`, `pg_sleep`, `frm`, `deadbeef`, `bonjour`, `modifié`, `select `,
  `SELECT `. Only the table names appear, in the URL path
  (`.../tables/public/Tâble "x" y/rows`), and the SQLSTATE in the `explorer`
  lines: expected: OK.
