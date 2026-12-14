#!/usr/bin/env bash
# Run llama-bench once per --n-cpu-moe value at a fixed context depth and
# report peak VRAM, free VRAM and speed. Used to pick n_cpu_moe for a new
# MoE model. Stop the orchestrator first so it does not hold the GPU.
set -uo pipefail

if [[ $# -lt 2 ]]; then
    cat <<EOF
Usage: $(basename "$0") <model.gguf> <n_cpu_moe...> [-- <extra llama-bench args>]

Example:
  $(basename "$0") ~/models/qwen4/UD-IQ4_XS/Qwen4-35B-A3B-UD-IQ4_XS-00001-of-00002.gguf \\
      22 20 18 16 -- -ctk q8_0 -ctv q8_0 -lm mmap -lzm on -ot per_layer_token_embd=CPU

Env: DEPTH (default 65536), THREADS (default 8)
EOF
    exit 1
fi

model=$1
shift
values=()
while [[ $# -gt 0 && $1 != "--" ]]; do
    values+=("$1")
    shift
done
[[ ${1:-} == "--" ]] && shift
extra=("$@")

depth=${DEPTH:-65536}
threads=${THREADS:-8}
total=$(nvidia-smi --query-gpu=memory.total --format=csv,noheader,nounits)
tmp=$(mktemp -d -t sweep-vram.XXXXXX)

printf '%-9s %-6s %-14s %-9s %-10s %-10s\n' n_cpu_moe status peak_vram_mib free_mib pp512_t/s tg64_t/s
for n in "${values[@]}"; do
    nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits -lms 500 >"$tmp/vram_$n" &
    smi=$!
    llama-bench -m "$model" -ngl 999 -ncmoe "$n" -fa on -t "$threads" \
        -d "$depth" -p 512 -n 64 -r 1 -o jsonl "${extra[@]}" >"$tmp/bench_$n.jsonl" 2>"$tmp/bench_$n.err"
    rc=$?
    kill "$smi"
    wait "$smi" 2>/dev/null

    peak=$(sort -n "$tmp/vram_$n" | tail -1)
    status=ok
    [[ $rc -ne 0 ]] && status=fail
    grep -q 'out of memory' "$tmp/bench_$n.err" && status=oom
    pp=$(jq -r 'select(.n_prompt > 0) | .avg_ts | floor' "$tmp/bench_$n.jsonl" 2>/dev/null)
    tg=$(jq -r 'select(.n_gen > 0) | .avg_ts * 10 | floor / 10' "$tmp/bench_$n.jsonl" 2>/dev/null)
    printf '%-9s %-6s %-14s %-9s %-10s %-10s\n' "$n" "$status" "$peak" "$((total - peak))" "${pp:--}" "${tg:--}"
done
echo "depth=$depth, peak includes the desktop; raw output: $tmp"
