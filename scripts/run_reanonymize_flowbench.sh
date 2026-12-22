#!/usr/bin/env bash
# 最終比較と同じ条件の FlowBench の trace を作り、run_reanonymize.sh で Crypto-PAn を鍵を変えて掛ける（#170）。
#
# 使い方: run_reanonymize_flowbench.sh FLOWBENCH_DIR FB_RULE_FILE OUT_DIR [JOBS]
#   FLOWBENCH_DIR  Flow-Bench の fork（tsuji1/Flow-Bench の routing-fib）の checkout
#   FB_RULE_FILE   FlowBench の trace を作る元の rule file（評価の経路表にも使う）
#   OUT_DIR        run_reanonymize.sh の出力先。ほかに flowbench_sha256.tsv（元の trace）と logs/fb_s<seed>.gen.log を書く
# 環境変数: FB_SEEDS（既定 "1 2 3"）、KEYS（既定 "0 1 2 3 4 5"。0 は宛先を変えない確認用）。
#           WAY・TAG_LENGTH・IDEAL_TYPE・CAPACITIES は run_final_entry_sweep.sh にそのまま渡る
# trace の作り方（-rd 0.70 1 -fd 1 1、10M packet）は run_final_entry_sweep.sh と同じ。同じ trace かは sha256 で確かめる。
set -euo pipefail

flowbench_dir=$(realpath "$1")
fb_rule=$(realpath "$2")
out_dir=$3
jobs=${4:-8}
fb_seeds=${FB_SEEDS:-"1 2 3"}
keys=${KEYS:-"0 1 2 3 4 5"}
repo_dir=$(cd "$(dirname "$0")/.." && pwd)
fib_flowbench=$repo_dir/third_party/fib-flowbench

mkdir -p "$out_dir/logs"
out_dir=$(cd "$out_dir" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

(cd "$flowbench_dir/source" && g++ -std=c++17 -O2 trace_generator.cpp -o "$work/flowbench-trace")
PYTHONPATH="$fib_flowbench/src" python3 -m fib_flowbench.cli isolate --rule-file "$fb_rule" --output "$work/rules.fb"
: > "$out_dir/flowbench_sha256.tsv"
: > "$work/spec.tsv"
for seed in $fb_seeds; do
  file=$work/fb_s$seed
  (cd "$work" && ./flowbench-trace -i rules.fb --isolated -f 1 -fw 32 -ft LPM -n 10000000 \
    -rd 0.70 1 -fd 1 1 -s "$seed" -o "$file.fbtrace" > "$out_dir/logs/fb_s$seed.gen.log" 2>&1)
  PYTHONPATH="$fib_flowbench/src" python3 -m fib_flowbench.cli to-sim \
    --trace "$file.fbtrace" --output "$file.txt" >> "$out_dir/logs/fb_s$seed.gen.log" 2>&1
  rm -f "$file.fbtrace"
  sha256sum "$file.txt" | awk -v l="FB s$seed" '{print l "\t" $1}' >> "$out_dir/flowbench_sha256.tsv"
  printf 'FB s%s\t%s\t%s\t%s\n' "$seed" "$file.txt" "$fb_rule" "$keys" >> "$work/spec.tsv"
done
cat "$out_dir/flowbench_sha256.tsv"

bash "$repo_dir/scripts/run_reanonymize.sh" "$work/spec.tsv" "$out_dir" "$jobs"
