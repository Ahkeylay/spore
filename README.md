# llama-p2p

GGUF-aware BitTorrent v2 (BEP-52) distribution and launcher for LLM models.

- **Quant/shard/mmproj selection** — models are minted as sharded torrents with per-file quantization metadata parsed from GGUF headers; `pull`/`run` fetch only the shards for the requested quant (e.g. `Q4_K_M`) plus the paired vision `mmproj` file on demand.
- **Inference-tied background seeding** — `run` keeps seeding the model in the background (with an upload cap) while inference is live; the download and the seed share one client.
- **Runner-agnostic execution** — `run` hands the resolved local model path to any runner: `llama-server`, `llama-cli`, `ik_llama`, or `Strata`. Arguments after `--` are passed through untouched.
- **Signed manifests** — every distribution carries an Ed25519-signed manifest (info hashes, per-file SHA-256, quant index, webseeds, trackers). Clients verify signatures and optionally pin a trusted pubkey; WebSeed mirrors (BEP-19) serve HTTP fallback.

## Quickstart

```sh
# Inspect a release card: quants, VRAM estimates, mmproj adapters, docs
llama-p2p info unsloth/Qwen3.8-27B-GGUF:Q4_K_M

# Pull a model by repo/quant (or a local .manifest.json path)
llama-p2p pull unsloth/Qwen3.8-27B-GGUF:Q4_K_M

# Pull, verify hashes, seed in background, then launch inference
llama-p2p run unsloth/Qwen3.8-27B-GGUF:Q4_K_M -- -ngl 99 -c 32768

# Mint a sharded torrent + signed manifest from a local GGUF dir/file
llama-p2p keygen --out publisher.pem
llama-p2p mint --model-id unsloth/Qwen3.8-27B-GGUF --key publisher.pem ./Qwen3.8-27B-GGUF
```

Useful `run` flags: `--quant`, `--save-dir`, `--port`, `--max-upload`, `--mmproj`, `--no-seed`, `--bin`, `--peer` (repeatable), `--index`, `--trusted-pubkey`. Flags may appear before or after the target argument; everything after `--` goes to the runner.

`llama-p2p info <target>` prints a release card (model ID, publisher pubkey, info hashes, per-quant size/VRAM table, mmproj adapters, release docs) and verifies the manifest's Ed25519 signature. `--readme` selectively downloads *only* `README.md` from the swarm (all `.gguf` files cancelled) and prints it — no model download.

Mints may bundle release docs (`README.md`, `*.pdf`, `config.json`) next to the GGUFs; they ship in the torrent and manifest (marked `is_doc`) but never participate in quant selection.

## Seeding existing cache folders (LM Studio etc.)

Scan a directory of already-downloaded `.gguf` files, match them against signed manifests by filename/size/SHA-256, and seed in place with zero-copy I/O:

```sh
# Dry run first: match & verify only, no sockets
llama-p2p seed-cache --dir "$HOME/.lmstudio/models" --index https://example.com/manifests --dry-run

# Then actually seed matched files
llama-p2p seed-cache --dir "$HOME/.lmstudio/models" --index https://example.com/manifests
```

`--index` accepts a local directory of `.manifest.json` files or an HTTP base with `index.json`.

## Build from source

Requires Go ≥ 1.27.

```sh
git clone https://github.com/<you>/llama-p2p && cd llama-p2p
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o llama-p2p ./cmd/llama-p2p
```

Prebuilt static binaries for windows/amd64, linux/amd64, linux/arm64, and darwin/arm64 are attached to each release with `SHA256SUMS.txt`.