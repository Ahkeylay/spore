# Spore

**Post-quantum private AirDrop, LAN GPU mesh, GGUF safety scanner, and P2P distribution for open-source AI — in a single 15 MB binary.**

`spore` is a zero-CGO Go CLI & interactive TUI (`CGO_ENABLED=0`) built on **NIST FIPS 203 (`ML-KEM-768`) + FIPS 204 (`ML-DSA-65`) + `Ed25519` hybrid post-quantum cryptography** (native in Go 1.27 stdlib, zero external crypto deps):

- **Post-Quantum Private Sharing (`spore share <any-model-file-or-dir>`)** — end-to-end encrypted **TLS 1.3 `X25519MLKEM768` (FIPS 203)** with exact SHA-256 cert pinning + Bearer auth for private fine-tunes, datasets, LoRAs, or *any* large file (zero public DHT, zero plain HTTP).
- **Post-Quantum LAN GPU Mesh (`spore share --serve` + `spore connect`)** — turn your desktop GPU into a PQ-encrypted private OpenAI + Anthropic endpoint for your MacBook or team (`Pi`, `Cursor`, `Claude Code`, `Codex`, `Open WebUI`, `LM Studio`) in 1 command.
- **Public Decentralized Mesh (`spore share --global` / `spore pull`)** — hybrid `Ed25519 + ML-DSA-65` signed manifests over **BitTorrent v2 (BEP-52)**, **OpenFace**, **Hugging Face**, multi-mirror indexes, and **BEP-44 DHT**.
- **5ms GGUF Safety Firewall (`spore scan`)** — inspects GGUF v2/v3 headers and `tokenizer.chat_template` Jinja strings on every download to catch SSTI / malicious template payloads before a model ever loads.

---

## Why `spore`?

- **Zero-config GPU Auto-Tune & Per-Model Presets** — detects NVIDIA (CUDA), AMD Radeon (Windows DXGI + Linux ROCm/DRM), Intel Arc, and Apple Silicon unified memory. Automatically picks the best quant (`:auto`), GPU offload (`-ngl`), safe context window, Flash Attention, and optimal CPU thread count — or tune & save custom per-model presets (`spore tune`).
- **Built-in pi-inspired Terminal Chat (`spore chat`)** — streams reasoning models (`Qwen3`/`3.5`, `DeepSeek-R1`) with live thinking indicators, auto-collapsing thought blocks (`/think` to expand), live `tok/s` & context usage footer, `Ctrl+C` per-turn cancel, auto-paired vision `mmproj`, and a local OpenAI API endpoint.
- **Selective quant, shard & vision `mmproj` downloads** — models ship as hybrid BEP-52 torrents with quant tags parsed from filenames (falling back to GGUF v2/v3 binary headers). Pull only `Q4_K_M` + paired `mmproj` without touching the other 100 GB of quants. Also falls back seamlessly to **OpenFace** and **Hugging Face** (`org/repo:auto`).
- **Decentralized release cards** — `README.md`, `*.pdf`, and `config.json` ship inside the torrent as release docs (`is_doc`). Run `spore info <model> --readme` to verify and read the model card *before* downloading gigabytes of weights.
- **Publisher accountability without downloader surveillance** — publishers sign 2 KB JSON manifests with Ed25519, independent auditors can attach cryptographic co-signatures (`spore attest`), clients pin keys on first use (`TOFU`), bind `.torrent` infohashes, and verify SHA-256 digests — with zero accounts and zero KYC.
- **Built-in 5ms GGUF safety scanner (`spore scan`)** — statically inspects GGUF v2/v3 headers and `tokenizer.chat_template` Jinja strings on every pull/verify to catch SSTI / malicious template payloads before a model ever loads.
- **Zero single-platform chokepoint** — multi-mirror `--index` failover (`spore config mirrors add <codeberg|ipfs|local>`), zero-server **BEP-44 Ed25519 mutable BitTorrent DHT** catalog pointers (`spore dht-index`), and **immutable takedown-proof archiving** (`spore pin --export ./usb`) preserve weights + README + PDFs forever.
- **Solves hit-and-run P2P swarms** — `run` & `chat` seed in the background with an adjustable MB/s upload cap (`spore config upload-cap 2`), `seed-cache --auto` seeds your existing **LM Studio, Ollama, and Hugging Face** libraries with **zero disk duplication**, and `daemon install` keeps seeding quietly on login.
- **1-click GPU runner & runner-agnostic `.gguf` files** — `spore setup` auto-installs official `ggml-org/llama.cpp` (NVIDIA CUDA + DLLs, AMD/Intel Vulkan, or Apple Metal) or works with your existing `llama-server`, `llama-cli`, `ik_llama`, and `strata` installs.
- **Zero-egress LAN, Private Swarms & Relay (`--lan-only`)** — built-in BEP-14 LAN multicast discovery, `spore swarm` Ed25519 invite tokens, and self-hosted `spore relay` let teams sync 40+ GB models across workstations at gigabit/10GbE speeds with zero cloud egress and zero Kubernetes.

---

## Install

### Windows (PowerShell)
```powershell
irm https://raw.githubusercontent.com/Ahkeylay/spore/main/scripts/install.ps1 | iex
```

### Linux & macOS
```sh
curl -fsSL https://raw.githubusercontent.com/Ahkeylay/spore/main/scripts/install.sh | sh
```

Both installers download the latest static binary from GitHub Releases and verify it against `SHA256SUMS.txt`.

---

## Quickstart

### Interactive TUI (Zero Flags Needed)
Just run `spore` with no arguments (or `spore ui`) to open the 4-flow interactive TUI — search P2P + Hugging Face, share over LAN or globally, seed LM Studio/Ollama zero-copy, or configure your GPU runner & upload cap in seconds:

```sh
spore
```

### Smart Shorthand & Harness Handoff
```sh
# Pull & chat with ANY model (P2P verified -> OpenFace -> Hugging Face + auto-seeds P2P!)
spore unsloth/Qwen3-4B-GGUF

# Search live across P2P swarms + Hugging Face GGUFs (ranked by community traction)
spore Inkling-2-Mini

# Expose a clean Auto-Tuned OpenAI API (:11435/v1) for Pi, Cursor, Claude Code, Codex, or Open WebUI
spore serve unsloth/Qwen3-4B-GGUF:auto

# Write pulled models straight into your LM Studio models folder (optional bridge)
spore config save-dir lmstudio
```

### 1-Command LAN & Global P2P Share
Send any `.gguf` file or model folder across machines at full local gigabit speed — or globally across the internet over public P2P DHT + trackers with zero relay server needed:

```sh
# LAN (fastest):
spore share ./Qwen3-27B-Q4_K_M.gguf

# Global Internet P2P (prints a worldwide magnet command):
spore share --global ./Qwen3-27B-Q4_K_M.gguf

# On receiver — paste the 1-line command printed above:
spore pull http://192.168.1.42:7881
```

### CLI Power Commands
```sh
# 1. Pull & chat with ANY model (P2P index -> OpenFace -> Hugging Face) with Auto-Tune GPU fit
spore chat unsloth/Qwen3-4B-GGUF:auto

# 2. Tune & save per-model inference settings (context, GPU layers, flash-attn, thinking mode)
spore tune ./Qwen3-4B-Q4_K_M.gguf

# 3. Adjust your global background seeding upload cap (in MB/s, 0 = unlimited)
spore config upload-cap 5

# 4. Inspect a release card (quants, VRAM fit, ~tok/s, safe context) & preview README.md
spore info unsloth/Qwen3-27B-GGUF --readme

# 5. Install/update official GPU-accelerated llama.cpp (NVIDIA CUDA / AMD Vulkan / Apple Metal)
spore setup --force

# 6. Manage your local cache, keyring, and lifetime swarm ratio
spore ls
spore stats
spore keyring list
spore rm Qwen3-27B
```

---

## Seed Your Existing LM Studio / Hugging Face Cache (Zero Disk Copy)

Already have gigabytes of `.gguf` models on disk? Help keep open-weight swarms fast without duplicating a single byte (files are opened strictly read-only):

```sh
# Preview matches against verified manifests (no network sockets)
spore seed-cache --auto --dry-run

# Seed all matched models from LM Studio / spore / HF caches
spore seed-cache --auto --max-upload 2048

# Optional: install a native background seeder (Windows Task / systemd / LaunchAgent)
spore daemon install --auto --max-upload 2048
```

---

## LAN & Air-Gapped Teams (`--lan-only`)

Sync models across local machines at full LAN speed without hitting external networks, trackers, or cloud egress:

```sh
# Seeder workstation on your LAN:
spore seed --lan-only --data-dir ./models ./org__model.torrent

# Client workstations (BEP-14 multicast auto-discovers the LAN seeder):
spore run --lan-only --trusted-pubkey "<ORG_PUBKEY>" ./org__model.manifest.json:auto -- -ngl 99
```

See [docs/ENTERPRISE.md](docs/ENTERPRISE.md) for Enterprise Fleet Edition, Managed Release Boost, and OEM/SDK options.

---

## For Model Publishers & Quantizers

Publish a censorship-proof, Ed25519-signed release mirror in two commands—either from a local folder or directly from Hugging Face (with BEP-19 WebSeed fallback pre-wired):

```sh
# Generate your Ed25519 publisher keypair once (keep publisher.pem private!)
spore keygen --out publisher.pem

# Option A: Mint from a local GGUF folder (include README.md, *.pdf, config.json)
spore mint --model-id org/MyModel-GGUF --key publisher.pem \
  --hf-webseed org/MyModel-GGUF ./MyModel-GGUF

# Option B: Stage & mint directly from a Hugging Face repo
spore mint --from-hf org/MyModel-GGUF --hf-quant Q4_K_M --key publisher.pem
```

### Automated GitHub Action for Model Releases
Drop our composite action into any release workflow so every new quant automatically publishes a signed manifest + `.torrent`:

```yaml
- uses: Ahkeylay/spore/.github/actions/mint-release@main
  with:
    model-id: org/MyModel-GGUF
    from-hf: org/MyModel-GGUF
    private-key-pem: ${{ secrets.SPORE_SIGNING_KEY }}
```

---

## Build from Source

Requires Go ≥ 1.27 (`CGO_ENABLED=0`):

```sh
git clone https://github.com/Ahkeylay/spore && cd spore
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o spore ./cmd/spore
```

Prebuilt static binaries for `windows/amd64`, `linux/amd64`, `linux/arm64`, and `darwin/arm64` are attached to each release with `SHA256SUMS.txt`.
