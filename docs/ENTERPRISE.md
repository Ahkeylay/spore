# Spore Pricing & Self-Serve Tiers

Spore's core P2P distribution CLI, BitTorrent v2 engine, Ed25519 verification, GGUF safety scanner, LAN/Global sharing, and LM Studio / Ollama / OpenAI bridges are **100% free and open source (MIT)** — forever.

## Neutral Protocol Architecture (Not a Model Host)
- **Spore is neutral open-source peer-to-peer protocol tooling** (like `git`, `curl`, `rsync`, or `BitTorrent`).
- **Zero hosted consumer weights:** `spore-index` contains only 2 KB JSON metadata pointers and Ed25519 signatures — never model binaries. Users can point `--index` at any multi-mirror list (Codeberg, IPFS, self-hosted HTTP, USB) or resolve catalogs directly over the BitTorrent DHT (`BEP-44`).
- **Publisher accountability without downloader surveillance:** Publishers and community auditors sign manifests & attestations with Ed25519 keys, while downloaders remain completely anonymous with zero accounts and zero KYC.
- **Commercial tiers fund neutral enterprise fleet tooling & private infrastructure** so teams can sync *their own* models securely without cloud egress bills.

When teams, fine-tuners, or AI labs outgrow DIY home bandwidth and want zero-maintenance infrastructure, every paid tier is **self-serve, transparent, and instant** (no mandatory sales calls).

---

## Self-Serve Tiers

| Tier | Best For | What You Get | Pricing |
| :--- | :--- | :--- | :--- |
| **Community (Free / MIT)** | Indie devs, local AI hobbyists, researchers | Full `spore` CLI/TUI, LAN & global P2P sharing, Hugging Face fallback + auto-decentralization, zero-copy LM Studio/Ollama seeding, `spore serve` OpenAI endpoint, `spore mint` & self-hosted `spore relay`. | **\$0 / forever** |
| **Spore Pro Teams** | AI startups, dev teams, distributed GPU fleets | **Hosted zero-config global Relay** (works across strict corporate NATs/firewalls with short URLs), **Managed Private Team Swarms** (Ed25519 org keys + instant invite links + audit logs), priority NAT traversal, and fleet bandwidth dashboard. | **\$19 / seat / mo** *(or \$99/mo flat up to 10 nodes)* |
| **Spore Publisher Boost** | Open-weight labs, fine-tuners, quantizers | **Day-1 high-bandwidth global seedboxes** (10 Gbps+ PoPs) that pin and seed your release 24/7 from minute zero, verified publisher badge in `spore-index`, live peer/download telemetry, and zero cloud egress surprise bills. | **\$49 / release** *(30-day high-speed pin)* or **\$199 / mo** unlimited releases |
| **Enterprise Air-Gap / OEM** | Regulated industries, defense, hardware OEMs | Custom air-gapped deployment packages, SSO/SAML key management, SLA support, or embedding Spore's Go SDK inside commercial desktop/edge software. | **Custom** *(only tier that needs a call)* |

---

## Why Teams Switch to Spore (Real Cost Math)

Distributing a **40 GB model** to **50 workstations or 200 CI/inference nodes**:

- **AWS S3 / Cloud Object Storage egress (\$0.09/GB):**
  - 50 machines = 2 TB egress → **\$180 per model update**
  - 200 nodes × 4 updates/month = 32 TB → **\$2,880 / month**
- **Spore (`--lan-only` or Private Swarm):**
  - Pull once from upstream → sync across all 50–200 machines peer-to-peer at gigabit/10GbE LAN speed → **\$0 cloud egress** + Ed25519 cryptographic integrity on every byte.
- **Self-hosted `spore relay`:** Included free in the single binary (`spore relay --listen :8443`) whenever you prefer running your own infrastructure.
