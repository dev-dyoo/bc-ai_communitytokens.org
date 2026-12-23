# 0053. Artificial Analysis scores reach the catalog through a weekly two-job refresh that fails closed

## Status

Proposed

## Context

ADR 0043 gave the recommender an embedded catalog, `internal/recommend/catalog.json`, that cites Artificial Analysis. Commit 385bce0 added `cmd/ct-catalog-refresh` and `.github/workflows/refresh-catalog.yml` to read new scores each week. The maintainer decided to publish the scores in the catalog as designed, with Artificial Analysis's attribution. The repository secret `ARTIFICIAL_ANALYSIS_API_KEY`, a free-tier key, was set on 23 December 2026.

A review of that commit found these defects:

- The parser kept zero rows on the free endpoints' shapes, which carry no open-weights field.
- `fetched_at` moved even when nothing was read, and scores never expired.
- A run where some endpoints failed still exited 0.
- Alias matching by substring handed entries other models' scores: FLUX.1 [dev], Fish Audio Drama 3, and a Qwen4 Xhigh reasoning row while ct-agent serves thinking off.
- `normalizeTier` mixed Artificial Analysis scales with the curated 62 to 95 tiers.
- The parser read page 1 of the 5 language pages, and never read speech-to-text.
- The `/data/...` fallback paths do not exist, and the fallback hid the error underneath.
- The HTTP client followed redirects to other hosts, and to `http`, with the key.
- Text from Artificial Analysis reached the pull request body unescaped, where an `@name` would mention a user.
- The attribution line and the non-endorsement statement were missing.
- One job held write permissions and the key together.
- `GITHUB_TOKEN` cannot open pull requests here: `scripts/repo-settings.sh` pins "Allow GitHub Actions to create and approve pull requests" off (`can_approve_pull_request_reviews: false`).
- From the second week, `git push --force-with-lease` was refused as stale, because the fresh checkout has no tracking ref for the branch.

The API as read on 23 December 2026 with the free key: every endpoint answers `{"tier":"free","data":[...]}`. `/language/models/free` adds `intelligence_index_version` and `pagination`, 200 rows a page over 5 pages, read with `?page=N`. Its rows carry a UUID `id`, `name`, `slug`, `model_creator` and `evaluations`, where `artificial_analysis_intelligence_index` is often null. The text-to-image, text-to-speech and text-to-video rows carry `elo` and `ci_95`. The speech-to-text rows carry `aa_wer_index`, where lower is better, and no slug. The limit is 100 requests a day, in `X-Ratelimit-Limit`. The paid list `/language/models` answers 403 to a free key.

## Decision

- A weekly workflow, `.github/workflows/refresh-catalog.yml`, runs on Mondays at 11:23 UTC and by `workflow_dispatch`, in two jobs.
  - `refresh` holds the key and a token with `contents: read` alone. It runs `go run ./cmd/ct-catalog-refresh --catalog internal/recommend/catalog.json --report-out "${RUNNER_TEMP}/refresh-summary.md"`, adds the report to the job summary whether the run passed or failed, and runs the recommender tests on the result. When the catalog changed, it uploads the catalog and the report as the artifact `refresh-catalog`, kept 7 days. Without the key the job passes with a notice. It restores the Go caches, as `ci.yml` does.
  - `publish` runs when the catalog changed. It holds no Artificial Analysis key, restores no cache, and its `GITHUB_TOKEN` has `contents: read`. With the optional secrets `CT_REFRESH_APP_ID` and `CT_REFRESH_APP_PRIVATE_KEY` both set, it mints a token for the refresh GitHub App with `contents: write` and `pull-requests: write`, and runs `scripts/refresh-catalog-pr.sh`. Without them, its summary gives the commands that open the pull request by hand from the artifact, and the job passes.
- The command fails closed. It exits 0 when every endpoint answered, and writes the catalog only when an entry's score, Artificial Analysis name or score metric changed; `fetched_at` moves with that write alone. It exits 1 on any failed endpoint or invalid input and leaves the catalog as it was; the report still names each failure. It exits 2 on a usage error.
- A catalog entry takes a score from the Artificial Analysis row whose `id` it pins. A row matches an entry by that id alone.
- Tiers stay on the curated 62 to 95 scale. The catalog keeps the maintainer's own tiers, and a refresh leaves them as they are. When the recommender ranks, the entries scored on one board share out their curated tier values in score order. An entry whose score goes away ranks on its own curated tier again. For speech-to-text a lower `aa_wer_index` ranks higher.
- Every surface that shows these figures carries the line `Source: Artificial Analysis (https://artificialanalysis.ai)` and the notice `Model tiers and picks are derived by Community Tokens from Artificial Analysis data and do not represent the views or endorsement of Artificial Analysis.` The report opens with both, so the job summary and the pull request body carry them, and `scripts/refresh-catalog-pr.sh` refuses a report that lacks either.
- `scripts/refresh-catalog-pr.sh` puts the catalog on `chore/refresh-model-catalog` as one commit on `origin/main` and opens or updates the branch's pull request against `main`.
  - It records the branch's tip from origin and pushes with `--force-with-lease=chore/refresh-model-catalog:<that tip>`, empty when the branch is new. A fresh checkout needs no tracking ref, and a push made by anyone else after the read is refused.
  - It refuses, exit 1, when a commit on the branch that `main` lacks has an author or committer other than the identity it commits with. A maintainer's commit is never overwritten.
  - It edits only an open pull request whose head is this repository's own branch. The repository is public, and `gh pr list --head` also lists a fork's pull request from a branch of the same name, which the script leaves alone.
  - It refuses when `main`'s catalog changed after the commit the refresh read, so the copy undoes no change made on `main` since.
  - It reaches origin through `gh auth git-credential` with `GH_TOKEN`, which stays out of remote URLs and files.
  - `scripts/test/test_refresh_catalog_pr.sh` tests each case against a scratch origin and a fake `gh`.
- The workflow pins `actions/checkout` v7.0.1, `actions/cache` v6.1.0, `actions/upload-artifact` v7.0.2, `actions/download-artifact` v8.0.2 and `actions/create-github-app-token` v3.5.0, each by commit SHA.

## Consequences

- A push made with the App's token starts the `ci` workflow on the branch, so the pull request gets a `ci-status`. The App is the pull request's author, so a maintainer can approve it.
- Until the App is set up, each refresh that changes the catalog waits for a maintainer to run the summary's commands within 7 days. That pull request is the maintainer's own, and GitHub lets no author approve their own pull request.
- A red run writes nothing and opens nothing. A week with a failed endpoint keeps the previous catalog unless someone runs the workflow again.
- A maintainer's commit on the refresh branch stops the weekly update of that branch until the commit is merged or moved and the branch deleted.
- A model reaches the catalog when someone pins its row id. Rows that no entry pins stay out.
- A run spends about 9 of the free tier's 100 requests a day: 5 language pages and one request for each of the 4 media lists.
- The App's private key is one more secret to keep and rotate.

## Options turned down

- **`GITHUB_TOKEN` opens the pull request.** It needs "Allow GitHub Actions to create and approve pull requests", which `scripts/repo-settings.sh` pins off. A push or pull request made with `GITHUB_TOKEN` starts no workflow run, so its pull request would never get a `ci-status`.
- **`peter-evans/create-pull-request`.** The repository's Actions policy allows GitHub-owned actions alone.
- **A personal access token.** Its pull requests carry the maintainer as author, so the maintainer cannot approve them.
- **Matching rows to entries by alias substrings.** Substrings matched other models' rows, such as FLUX.1 [dev], Fish Audio Drama 3 and a Qwen4 Xhigh reasoning row.
