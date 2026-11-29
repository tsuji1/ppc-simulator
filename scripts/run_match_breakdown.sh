#!/usr/bin/env bash
# #163: オーバーマッチ・アンダーマッチが VPC のミスをどれだけ増やしているかを、実 trace ごとに cmd/match_breakdown で測る。
#
# 使い方: run_match_breakdown.sh DSTLEAF_DIR TRACE_LIST OUT_DIR [PARALLEL]
#   DSTLEAF_DIR  <slug>.dstleaf が並ぶディレクトリ（index_probe_explore の -export。slug は label の英数字・.-以外を _ にしたもの）
#   TRACE_LIST   final_entry_sweep_traces.tsv（label <TAB> trace <TAB> rule。label だけ使う）
#   OUT_DIR      csv/（<slug>_summary.csv・_breakdown.csv・_static_l.csv）、parity/、logs/、bin/ を作る
#   PARALLEL     同時に回す trace の数（既定 2。1 本で容量 5 つを並列に回す）
# 環境変数: CAPACITIES（既定 4096..65536）、PACKETS（既定 10000000）、WAY（既定 8）、PARITY_TRACE（照合する label、既定 WIDE 26-03）
#
# 照合: PARITY_TRACE について variable_index_explore -mode static を同じ dstleaf で回し、L ごとの全 packet の hit 数が
# match_breakdown の _static_l.csv と一致するかを parity/check.txt に書く（一致しなければ exit 1）。
set -euo pipefail

dstleaf_dir=$(realpath "$1")
list=$(realpath "$2")
out=$3
par=${4:-2}
caps=${CAPACITIES:-4096,8192,16384,32768,65536}
packets=${PACKETS:-10000000}
way=${WAY:-8}
parity=${PARITY_TRACE:-WIDE 26-03}
go=${GO:-go}

mkdir -p "$out"/{csv,parity,logs,bin}
out=$(realpath "$out")
"$go" build -o "$out/bin/match_breakdown" ./cmd/match_breakdown
"$go" build -o "$out/bin/variable_index_explore" ./cmd/variable_index_explore
git rev-parse HEAD > "$out/commit.txt"

slugify() { printf '%s' "$1" | tr -c 'A-Za-z0-9.-' '_'; }

one() {
  local label=$1 slug
  slug=$(slugify "$label")
  "$out/bin/match_breakdown" -trace "$dstleaf_dir/$slug.dstleaf" -name "$label" -max "$packets" \
    -capacity "$caps" -way "$way" -out "$out/csv" > "$out/logs/$slug.log" 2>&1
  echo "done $label"
}
export -f one slugify
export out dstleaf_dir packets caps way

grep -v '^#' "$list" | cut -f1 | grep -v '^$' | tr '\n' '\0' | xargs -0 -n 1 -P "$par" bash -c 'one "$1"' _

# 照合
pslug=$(slugify "$parity")
"$out/bin/variable_index_explore" -mode static -trace "$dstleaf_dir/$pslug.dstleaf" -name "$pslug" -max "$packets" \
  -capacity "$caps" -way "$way" -index direct -lmin 9 -lmax 24 -jobs 16 -out "$out/parity" > "$out/logs/parity.log" 2>&1
awk -F, '
  FNR == 1 { next }
  FILENAME ~ /_static_l\.csv$/ { mine[$2 "," $4] = $8; next }
  $3 !~ /^L=[0-9]+$/ { next }
  { sub(/^L=/, "", $3); key = $4 "," $3; n++; if (!(key in mine)) { print "missing " key; bad++ } else if (mine[key] != $7) { print "differ " key " explore=" $7 " match_breakdown=" mine[key]; bad++ } }
  END { printf "compared %d (capacity, L) pairs, %d mismatches\n", n, bad; exit bad > 0 }
' "$out/csv/${pslug}_static_l.csv" "$out/parity/${pslug}_static.csv" | tee "$out/parity/check.txt"
