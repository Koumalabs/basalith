# Before the first public release

A checklist for **the project owner** to work through, in order, before making
the repository public and publishing the first release. Until every box is
checked, the repository contains placeholder values that lead nowhere.

## 1. Reserve the names

- [x] The **GitHub account (or organization)** that hosts the `basalith`
  repository: the `Koumalabs` organization (`Koumalabs/basalith`).
- [x] The **domain** that serves the install script and the project's email
  addresses: `basalith.dev`.
- [ ] Optionally, an **image registry**: until one is reserved, the PgBouncer
  image is built on the server and no image is published.
- [ ] A **trademark search** on the name "Basalith" before the public
  announcement (the availability of the name on GitHub, Docker Hub and as
  `.dev` / `.sh` was checked on 2026-11-10, not the trademark).

## 2. Replace the placeholder values

The values below were placeholders; the first four are replaced (2026-12-05).
The search below must find nothing outside `docs/superpowers/` and this file.

| Placeholder | What it is | Where it is |
|---|---|---|
| `OWNER` → `Koumalabs` | GitHub account of the repository | `internal/release/fetch.go` (`DefaultBaseURL`, the releases address); `deploy/install/install.sh` (default address when `BASALITH_BASE_URL` is empty) |
| `get.basalith.example` → `basalith.dev` | domain of the install script | `README.md`; the documentation pages (the script itself does not contain it) |
| `conduite@basalith.example` → `conduct@basalith.dev` | address for conduct reports | `CODE_OF_CONDUCT.md` |
| `securite@basalith.example` → `security@basalith.dev` | address for security reports | `SECURITY.md` |
| development public key | the cosign key that verifies releases | `internal/release/cosign.pub`, and its copy in `deploy/install/install.sh` |

To find everything that is left (the `OWNER` occurrences in the tests' SQL,
`CREATE DATABASE … OWNER …`, have nothing to do with this):

```sh
grep -rn "OWNER/\|OWNER :\|OWNER,\|owner: OWNER\|get\.basalith\.example\|@basalith\.example" \
  --include='*.md' --include='*.go' --include='*.sh' --include='*.yml' --include='*.yaml' . \
  | grep -v "^./docs/superpowers"
```

The plans and the design (`docs/superpowers/`) quote these values to describe
them: they are not part of the distribution.

- [ ] The release replaces `@MIN_VERSION@` in `deploy/install/install.sh` with
  the tag's number (without it the script refuses to run): the GoReleaser hook
  `deploy/release/prepare.sh` writes `build/release/install.sh` and
  `build/release/version.txt`. `basalith.dev` must serve the
  `install.sh` **published with the latest release** (the copy in
  `build/release/`, never the one in `deploy/install/`).
- [x] `OWNER` replaced everywhere.
- [x] `get.basalith.example` replaced everywhere. The domain serves
  `install.sh` over HTTPS through the website's redirect (section 8).
- [x] The two `…@basalith.example` addresses replaced (never a personal
  address of the owner).
- [ ] `security@basalith.dev` and `conduct@basalith.dev` exist and receive
  mail (send a test to each).

## 3. The signing keys

The real key pair was generated on 2026-12-05; the repository holds its public
key.

- [x] Generate the real pair: `cosign generate-key-pair` (private key
  encrypted with a password).
- [x] Replace `internal/release/cosign.pub` with the public key, and the copy
  in `deploy/install/install.sh`. The two must be identical.
- [x] Create the **GitHub environment `release`** (Settings, Environments),
  limit it to `v*` tags (*Deployment branches and tags*). Recommended, not
  done: require a reviewer.
- [ ] Put the secrets `COSIGN_PRIVATE_KEY` and
  `COSIGN_PASSWORD` in it as **environment secrets**, not repository secrets:
  a pushed branch then cannot read them. The private key never goes in the
  repository. The `release` job of `release.yml` uses this environment; only
  the GoReleaser step sees the secrets, and the web interface is built by a
  separate job with no secrets.
- The real signatures are recorded by cosign in the public **Rekor** log: the
  verification that follows the release must be able to reach it.
- A trial release on another repository publishes where it runs (the
  repository comes from the git remote). The `OWNER` addresses in
  `install.sh` and in `internal/release/fetch.go` still point to the original
  repository: for the trial, replace them or pass `BASALITH_BASE_URL`.
- [ ] Back up the private key outside GitHub (losing it means every user has to
  change the public key).
- [ ] Publish a trial release on a private repository, and verify it end to
  end: `install.sh` accepts the signature, and refuses a modified file.

## 4. Clean up the repository

- [x] Remove **section 13** of
  `docs/superpowers/specs/2026-11-10-basalith-design.md` ("Context: the owner's
  VPS"), then search for the hosting provider's name and the owner's trade name
  quoted in section 13 of the spec and in the mockups (`docs/design/maquettes`),
  and remove them everywhere, including the other documents in
  `docs/superpowers/`. Also search for the owner's personal name and email.
  Outside Git history, `grep -rniE` on these terms must find nothing.
- [x] Decide about the Git history: start from a clean history (one commit,
  author `freezer71` with the GitHub `noreply` address) in a new repository,
  `Koumalabs/basalith`. The old history holds
  the owner's personal email in every commit and private details in old
  mockups. Pull requests keep their commits on GitHub even after a force push,
  so the old repository `freezer71/basalith` stays private as an archive.
- [ ] Check that `docs/superpowers/` (plans and design) is really what you want
  to make public.
- [ ] Reread `README.md` and the documentation pages (`site/src/content/docs/`)
  with the real values.

## 5. The legal side

- [ ] **Have a lawyer review `CLA.md`** before the first external
  contribution. It is an adaptation of the Apache Software Foundation's ICLA
  2.2, which also grants the right to redistribute under other licenses (hosted
  offering). Points to put to the lawyer, as questions:
  - Who is the contracting party (the owner personally, a sole proprietorship)?
    What happens to the agreement if the project moves to a company: is an
    assignment provided for?
  - Which French copyright formalities apply to a license of this kind (scope,
    duration, territory, remuneration)? What happens to the author's moral
    rights?
  - Which governing law, which jurisdiction, and which version prevails, the
    French one or the Apache English original?
  - Is a GitHub comment a valid consent? What to do about minor contributors?
    How to handle the employer's agreement, since there is no corporate CLA?
  - Is the "in exchange" promise (keep publishing under AGPL-3.0 or a free
    license) compatible with the right to redistribute under other terms in
    point 2, and is its scope clear?
  - How long to keep the public file of signatures (GitHub identifier and
    date)? How to answer an erasure request?
  - Does the license of the ICLA itself (ICLA 2.2) allow this adaptation, and
    is the attribution enough?
- [x] Confirm the choice of the **AGPL-3.0** license (confirmed by the owner on
  2026-12-05).
- [ ] On GitHub (Settings, Actions, General): check **"Allow GitHub Actions to
  create and approve pull requests"**. Without this box, the image watch
  (`.github/workflows/image-watch.yml`) cannot open its pull requests. It uses
  no secret other than the token provided by GitHub Actions, and does not need
  a personal token.
- [ ] On GitHub: turn on *Private vulnerability reporting*, protect the `main`
  branch and require the `cla` check.
- [ ] Check that `.github/workflows/cla.yml` works on a trial *pull request*
  made from another account: `signatures/cla.json` fills up on the
  `cla-signatures` branch. The branch exists (it must stay unprotected: the
  action writes to it); `cla.yml` exempts the maintainer's `freezer71` account
  from signing, and the issue templates point to `Koumalabs/basalith`.

## 6. The logo

- [ ] Create the **simplified version of the logo for the favicon** (fewer
  facets: the details disappear at 16 px). The two current versions are in
  `docs/design/logo/`.

## 7. Verify on real machines

- [ ] Run through **`docs/verify-installer.md`** (installation) and
  **[`docs/verify-release.md`](verify-release.md)**
  (update, rollback, install script, uninstall) on a disposable VM of **each
  supported system**: Ubuntu 24.04, Ubuntu 26.04, Debian 12, Debian 13 (once on
  amd64, once on arm64 if possible), with a test subdomain, Let's Encrypt
  staging then production.
- [ ] The checks that automated tests cannot do, and that earlier tasks left to
  the VM:

  - [ ] **Postgres log trimming** (`basalith logs trim`): after a log flood (a
    script that causes thousands of errors), the file's real size (`du`) and
    its displayed size (`ls -l`) are the same (no sparse file) and Postgres
    keeps writing to its log.
  - [ ] **The hardened unit** for log trimming starts (isolated from the
    network, with a single capability) and **`docker exec` works** from it: the
    rotation requested from Postgres (`pg_rotate_logfile`) does happen.
  - [ ] **`journalctl` and rotation**: the pooler whose logs go through
    journald is read again after a restart, with no duplicate and no loss
    (cursor), and the copy on disk is capped.
  - [ ] **`ufw delete`**: on a server where UFW is active, `sudo basalith
    uninstall` removes the rule for port 80 and the pooler's rule; check what
    `ufw delete` does when a rule does not exist (exit code, message), and that
    the final message of the uninstall tells the truth.
  - [ ] **fail2ban**: starting the jail with `backend = systemd` on fail2ban
    1.0.2 (Debian 12, Ubuntu 24.04) can take more than 15 seconds; check that
    step 6 passes and that `fail2ban-client status` shows the jail.
  - [ ] **Update**: `sudo basalith upgrade` from one version to the next, then
    with a version that does not start (rollback), then
    `sudo basalith uninstall --keep-data` followed by a reinstall.

## 8. The website

The marketing site is in `site/` (Astro). Until launch it tells search engines
to stay away; launching means undoing that in three places at once.

- [ ] **Vercel project**: set **Root Directory** to `site`.
- [ ] **Legal notice variables**: set the eight `LEGAL_*` variables on the
  Vercel project, **Production** environment (names only here, never the
  values in the repository): `LEGAL_PUBLISHER_NAME`, `LEGAL_PUBLISHER_STATUS`,
  `LEGAL_TRADE_NAME`, `LEGAL_SIREN`, `LEGAL_ADDRESS`, `LEGAL_PHONE`,
  `LEGAL_EMAIL`, `LEGAL_DIRECTOR`. `LEGAL_PUBLISHER_STATUS` must contain the
  "EI" mention (entrepreneur individuel). A production build fails if one is
  missing or blank.
- [x] **Domain**: `SITE_DOMAIN` is `basalith.dev`, connected to the Vercel
  project, and `README.md` uses the same install URL. Do not write
  private details in the repository beyond the public domain.
- [ ] **Re-check the Vercel Inc. host address** shown on the `/legal` page
  against vercel.com/legal.
- [ ] **Re-check the Neon and Supabase verdicts** (`site/src/compare/data.ts`:
  claims, sources and dates) shortly before launch: vendor pages change.
- [x] **Remove all three noindex protections in one change**, with
  `site/test/deploy.test.ts` updated in the same change:
  - `LAUNCHED` is `true` in `site/src/config.ts` (no `noindex` meta tag, and
    the canonical URL is added);
  - the `X-Robots-Tag` header is gone from `site/vercel.json` (the
    `install.sh` redirect stays);
  - `site/astro.config.mjs` sets ``site: `https://${SITE_DOMAIN}` ``. Starlight
    then adds `@astrojs/sitemap` itself (its own dependency, no extra install),
    and `site/public/robots.txt` allows everything and names
    `https://<domain>/sitemap-index.xml`.
- [ ] In the Vercel project settings, keep "Automatically expose System
  Environment Variables" on: `/legal` reads `VERCEL_ENV` at build time, and
  without it production would show the Example values.
- [ ] **Check the deployed site**: `curl -fsSIL https://<domain>/install.sh`
  answers `302` then `200` on the release asset, `/legal` shows the real
  values, and no response carries `X-Robots-Tag: noindex`.
- [ ] Before pushing: from `site/`, `npm ci && npm run check && npm test &&
  npm run build`.

## 9. Publish

- [ ] The `release` environment and its secrets `COSIGN_PRIVATE_KEY` and
  `COSIGN_PASSWORD` exist (section 3).
- [ ] Create the tag `vX.Y.Z` (exactly three numbers: `v1.2.3`, no
  prerelease and no leading zero), **annotated** (`git tag -a`): the first line
  of its message becomes the summary in `release.json`, shown to administrators
  (280 characters at most, no control character; a lightweight tag gives an
  empty summary). GitHub Actions (`.github/workflows/release.yml`) refuses any
  other tag, then builds, signs and publishes: `basalith_linux_amd64`,
  `basalith_linux_arm64`, `checksums.txt`, `checksums.txt.sig`, `version.txt`,
  `install.sh` (prepared version), `release.json`, `components.json` and
  `basalith.spdx.json`. `version.txt`, `release.json`, `components.json` and
  `install.sh` are in `checksums.txt`, so they are covered by the signature.
  `release.json` and `components.json` are written by `deploy/release/manifest`
  (called by `deploy/release/prepare.sh`): see "Publish a security update"
  below.
  GoReleaser first creates a **draft** (invisible, not "latest"). The last step
  downloads it, verifies it (signature by cosign, then by `openssl` with the
  key of the published `install.sh`, checksums, version) and only then makes it
  public. If it fails, the draft stays a draft: nothing is served to users; fix
  the problem, delete the draft and the tag, and start again.
- Push tags **one at a time** and wait for each release to finish: the
  concurrency group keeps only one pending, another is canceled.
- [ ] Check that `/install.sh` on the website redirects to this release's `install.sh` (section 8).
- Local trial, without signing or publishing: `make release-snapshot`
  (goreleaser 2.20.2 and syft required), which fills `dist/` and
  `build/release/`.
- [ ] Change `CHANGELOG.md` from "Unreleased" to the version and its date.
- [ ] On a new server: `curl -fsSL https://<domain>/install.sh | sh`, end to
  end.
- [ ] Make the repository public.

## 10. Publish a security update

Servers check the latest published release every day. Those whose `updates`
module is on (the default) install, on their own at night, a release that is a
security update **for them**. What marks it: the `securitySince` field of the
signed `release.json`. The sequence:

1. **The alert.** The `alerts` module (or `basalith doctor`) reports "Postgres
   behind" when a Postgres minor newer than Basalith's came out more than 7 days
   ago with no Basalith release that embeds it. The feed is
   `https://www.postgresql.org/versions.json`.
2. **The pull request.** The `image-watch` workflow (every day, or by hand from
   the Actions tab) opens a request `image-watch/postgres-<version>` that
   updates the tag and the digest of the multi-architecture index in
   `internal/pgsetup/container.go`, `deploy/dev/compose.yaml` and the Go files
   that quote the image. For PgBouncer, a request `image-watch/pgbouncer-…`
   updates the Alpine image (digest), the PgBouncer version and the checksum of
   its archive in `deploy/pgbouncer/Dockerfile` (the latest release, whatever
   its minor: it is compiled from source, Alpine does not backport the security
   fixes). If the image no longer builds because a patch of `deploy/pgbouncer`
   is refused, read the top of the patch: it says why it exists and which test
   must pass without it. For
   Valkey, a request `image-watch/valkey-…` updates the digest of the pinned
   `valkey/valkey` tag in `internal/cachesetup/image.go` (the tag itself is
   moved by hand). Only one request is open at a time per image; a branch
   already pushed is not redone (delete it to run again). The CI is started by the same workflow on
   the branch (a request opened by GitHub Actions does not trigger the other
   workflows) and its result is written as a comment on the request. The
   workflow creates no release and no tag.
3. **The merge.** Read the change and the CI result, then merge.
4. **Mark the release.** If the minor or the package fixes a vulnerability,
   write the **number of the release you are about to publish** (for example
   `v1.4.2`) in `deploy/release/security-since` (a single line, nothing else),
   and commit that file on `main`. It changes only for a security release: the
   following releases carry it over without doing anything, which stops a
   normal release from hiding the security release from older servers. The
   file is empty as long as no security release has been published. The build
   refuses a number newer than the published tag.
5. **The annotated tag.** `git tag -a v1.4.2 -m "Postgres 18.7: fixes CVE-…"`,
   then push it alone: the first line of the message is the summary. For a
   normal release, do not touch `security-since`.
6. **After publishing.** Within the hour, `release.json` must be readable on
   the release (`gh release view v1.4.2`), with the right `securitySince`, the
   right Postgres minor and the right PgBouncer version. Servers that are
   behind install it the next night, in their time slot (04:00 by default).

A limit to know about: a hostile mirror can serve an old, validly signed
release as the "latest" and hide a newer security release (it cannot make
anyone install a release older than the one in place). The signature has no
expiry in this design.

`release.json` holds the version, `securitySince`, `postgres` (taken from
`internal/pgsetup`), `pgbouncer` (taken from the Dockerfile) and the summary.
Its strict reader (`internal/release`) refuses an unknown field: do not change
its format without changing the reader, in a release published **before**.

`components.json` holds, for `postgres`, `pgbouncer` and `valkey`, the version
and the exact image the release runs. The console compares it with what the
server has, to say what an update restarts. It is a file of its own because
v0.2.0 refuses an unknown field in `release.json`. Without it, or when it
cannot be read, the update is still offered, and the console says that every
service may restart: it can never hide a security release.

Before the first published release, `docs/verify-updates.md` must be run
through on a real server.
