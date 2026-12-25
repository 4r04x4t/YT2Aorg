# Research: free and cheapest fully-serverless hosting

Date: 2026-12-10 · Status: research input for [PLAN.md](../../PLAN.md) · Prices change often: re-check before deploying.

## 1. Question

Where can YT2Aorg run **fully serverless** for free, or as cheaply as possible?

YT2Aorg has two parts:

| Part | Needs |
|---|---|
| **Control plane**: Telegram webhook, web UI, job API | tiny traffic, HTTPS endpoint, scale to zero |
| **Worker**: one run per video | 1 vCPU, 1–2 GB RAM, disk ≥ one video, 2–30 min (sometimes 1–3 h), outbound internet |

**The cost driver is outgoing traffic (egress).** Every byte downloaded from YouTube is uploaded
again to archive.org, and most clouds bill outgoing traffic per GB. Compute is small.

Sample workload used for every estimate: **100 videos/month × 500 MB = 50 GB egress**, about
10 min × 1 vCPU × 2 GB per video.

## 2. Method

- Three research agents read official pricing and limits pages for 25 offerings; a fourth pass
  re-checked the deciding facts for the winner (Azure) directly on Microsoft's pages.
- Each figure is marked **verified** (read on the official page), **partial** (some figures from
  search snippets or memory) or **unverified**.

## 3. Worker options (where the video is processed)

| Provider / offering | Est. $/month (sample) | Free egress | Then $/GB | Max run | Disk | Card | Verified |
|---|---|---|---|---|---|---|---|
| **Azure Container Apps Jobs** | **0** | **100 GB** | 0.087 (NA/EU) | not found (spike) | 4 GiB ≤1 vCPU, 8 GiB >1 vCPU | yes | egress + grant **verified** |
| **Scaleway Serverless Jobs** | **0** | no per-GB charge (billed CPU+RAM only) | – | **24 h** | 10 GB (`/tmp` RAM-backed) | ? | **verified** (docs repo) |
| Modal | 0 (inside $30 credit) | 1 TB | 0.04 | 24 h | ? | ? | verified; Python-centric |
| IBM Code Engine Jobs | 0.14 | ? | not found | 24 h | ≤ RAM, up to 48 GB | likely | partial |
| Oracle Container Instances | ~0.5 | 10 TB | – | – | ~14 GB | yes | partial |
| AWS Fargate | ~0.9 | 100 GB | 0.09 | none | up to 200 GB | yes | partial |
| Fly.io Machines | ~1.3 | 0 | 0.02 | none | ? | yes | verified |
| Northflank | ~3.6 (inside $20 sandbox) | ? | 0.06 | ? | ? | yes | partial |
| Railway | 5 (plan minimum) | 0 | 0.05 | none | ? | ? | partial |
| Google Cloud Run Jobs | ~5.9 | 1 GB | ~0.12 | 7 days | in-memory, ≤32 GB | yes | partial |
| Cloudflare Containers | ~6.4 ($5 plan) | 1 TB | 0.025 | ? | 20 GB | yes | partial |
| Render jobs | ~7.3 | 5 GB | 0.15 | ? | ? | ? | verified |
| Leapcell | ~19.9 | 2 GB | 0.30 | **15 min** ✗ | ? | no | verified |
| AWS Lambda | ~0 | 100 GB | 0.09 | **15 min** ✗ | 10 GB | yes | partial |
| OCI Functions | 0 | 10 TB | – | **60 min** ✗ | ? | yes | partial |
| Hugging Face Spaces | ✗ | – | – | – | – | – | ToS (ML demos), YouTube blocks reported |
| DigitalOcean App Platform | ~25 | 200 GB | 0.02 | – | – | yes | no scale-to-zero |
| **GitHub Actions** | ✗ | – | – | – | – | – | **excluded**: Actions terms forbid serverless-app / unrelated workloads |

## 4. Control-plane options (bot webhook, web UI, API)

| Offering | Cost | Notes |
|---|---|---|
| **Azure Container Apps (app, scale to zero)** | 0 | Same free grant (180k vCPU-s, 360k GiB-s, 2M requests/month); same platform as the worker |
| Google Cloud Run service | 0 | Free tier covers it; would split platforms |
| AWS Lambda + function URL | 0 | Fine for control plane only |
| Cloudflare Workers | 0 | Go only via WASM → rewrite; skip |

## 5. Job store (database)

| Service | Free tier | Fit |
|---|---|---|
| **Turso (libSQL)** | 5 GB, 500M rows read / 10M written per month, no card | **Best**: SQLite dialect = same schema as local mode, pure-Go driver. Docs and blog disagree on archiving idle free DBs after 10 days → daily keep-alive query |
| Neon Postgres | 0.5–1 GB, 100 CU-h/project, scales to zero, fast resume | **Fallback** if Turso changes terms |
| Cloudflare D1 | 5 GB, daily caps | Outside Workers only via management REST API; skip |
| Supabase | 500 MB, **pauses after 7 days idle** | Risky for a quiet bot |
| Firestore | 1 GiB, daily caps | Not SQL; skip |
| Upstash QStash | 1000 msgs/day | Not needed: control plane can start worker runs directly via the provider API |

## 6. Recommendation (updated: user chose Scaleway; control plane later moved to Telegram Serverless, see telegram-serverless-and-spikes.md)

**Chosen stack: Scaleway Serverless Containers (control plane) + Scaleway Serverless Jobs (worker) + Turso.**

Verified on 2026-12-10 from Scaleway's own documentation sources (github.com/scaleway/docs-content,
`pages/serverless-jobs/` and `pages/serverless-containers/`), because the website blocks automated reading:

| Fact | Value | Source file |
|---|---|---|
| Jobs free tier | 400,000 GB-s + 200,000 vCPU-s per month | `serverless-jobs/faq.mdx` |
| Jobs price after free tier | €0.0000020/GB-s, €0.0000100/vCPU-s (≈ €0.055/h at 1.12 vCPU / 2 GB) | `serverless-jobs/faq.mdx` |
| Jobs billing basis | "strictly on resource consumption (Memory and CPU)"; ephemeral storage free | `serverless-jobs/faq.mdx` |
| Containers egress | "Ingress/Egress: Free of charge" | `serverless-containers/faq.mdx` |
| Containers free tier | separate 400,000 GB-s + 200,000 vCPU-s per month; min-scale 0 | `serverless-containers/faq.mdx` |
| Job run limits | timeout **24 h**, ephemeral storage **10 GB**, up to 6 vCPU / 16 GB RAM, 400 parallel | `serverless-jobs/reference-content/jobs-limitations.mdx` |
| Platform | image must be **linux/amd64**; gVisor sandbox; `/tmp` and `/dev` are **RAM-backed** | same |
| Networking | no dedicated IP; outbound ports 25/465 blocked | same |

What it means for YT2Aorg:

- **Sample workload (100 × 10 min at 1.12 vCPU / 2 GB) = 67,200 vCPU-s + 120,000 GB-s → €0.**
  The free tier covers about **49 worker-hours per month** (≈ 300 ten-minute videos).
- **No per-GB egress charge** is listed for Jobs (billing is CPU + memory only) and Containers
  egress is explicitly free → cost does not grow with video size, unlike Azure ($0.087/GB after
  100 GB). Example: 1,000 videos/month ≈ 167 h ≈ €9 total.
- 24 h timeout covers long VODs; 10 GB disk holds most videos with the size guard.
- Control plane starts one job run per video through the Scaleway Jobs API (job-definition start
  with per-run environment overrides), so no queue service is needed.

**Design rules forced by the platform:**
- Download to the job's file system (e.g. `/work`), **never `/tmp`** (RAM-backed → OOM).
- Build and push **amd64** images for Scaleway (arm64 still built for self-hosting).
- Telegram webhook hits a scale-to-zero container → expect cold starts; reply to Telegram fast and
  do slow work asynchronously.

**Still unverified (check by hand at sign-up):** whether a payment method is required, the exact
storage-per-memory table, and how often YouTube bot-checks Scaleway IPs.

**Alternatives kept as adapters:** Azure Container Apps (free up to 100 GB egress, verified),
Cloudflare Containers ($5/month, 1 TB egress), Fly.io ($0.02/GB). Modal ($30/month credit) needs a
Python launcher.

**Not serverless, but cheapest overall:** Oracle Cloud Always Free ARM VM (10 TB egress/month).

## 7. Risks for every cloud option

- **YouTube bot checks on datacenter IPs** ("Sign in to confirm you're not a bot") are reported for
  AWS, Azure and Hugging Face IPs and are likely everywhere in the cloud. Mitigations: cookies
  uploaded via the bot/web UI (stored encrypted), yt-dlp PO-token support, optional user proxy,
  and the home-worker option from PLAN profile B.
- **Free tiers change.** The store and worker launcher are ports, so switching provider is an
  adapter change. Re-check this page before each release.
- **Archive.org etiquette** applies regardless of hosting: whole channels need a collection that the
  user names. Archive.org creates own collections only for users with at least 50 items, so the first
  videos go to a public one.

## 8. Sources

- Azure bandwidth: https://azure.microsoft.com/en-us/pricing/details/bandwidth/
- Azure Container Apps pricing: https://azure.microsoft.com/en-us/pricing/details/container-apps/
- Azure Container Apps billing: https://learn.microsoft.com/en-us/azure/container-apps/billing
- Azure Container Apps storage: https://learn.microsoft.com/en-us/azure/container-apps/storage-mounts
- Google Cloud Run: https://cloud.google.com/run/pricing
- AWS Lambda: https://aws.amazon.com/lambda/pricing/ · AWS free data transfer: https://aws.amazon.com/blogs/aws/aws-free-tier-data-transfer-expansion-100-gb-from-regions-and-1-tb-from-amazon-cloudfront-per-month
- Oracle Always Free: https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm
- IBM Code Engine: https://www.ibm.com/products/code-engine/pricing
- Cloudflare Containers: https://developers.cloudflare.com/containers/pricing/
- Fly.io: https://docs.fly.io/about/pricing
- Koyeb: https://www.koyeb.com/pricing · Northflank: https://northflank.com/pricing · Railway: https://railway.com/pricing
- Render: https://render.com/pricing · Scaleway: https://www.scaleway.com/en/pricing/serverless/ · Scaleway docs sources: https://github.com/scaleway/docs-content/tree/main/pages/serverless-jobs
- Modal: https://modal.com/pricing · Leapcell: https://leapcell.io/pricing
- Turso: https://turso.tech/pricing · Neon: https://neon.com/pricing · Cloudflare D1: https://developers.cloudflare.com/d1/platform/pricing/
- Supabase pausing: https://supabase.com/docs/guides/platform/free-project-pausing · Upstash QStash: https://upstash.com/pricing/qstash
