#!/bin/sh
# Local secret scan of what a push would add. Usage: secretscan.sh <rev-range> (run in the repository root).
# Prints only the file, line number and the NAME of the pattern that matched, never the matched text.
# Exit status 0 = nothing matched, 1 = something matched (review it by hand, with the file and line).
set -u
range="$1"
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
# Added lines only, with their file name and the line number in the new file.
git diff -U0 --no-color "$range" | awk '
  /^\+\+\+ b\// { file = substr($0, 7); next }
  /^\+\+\+ /    { file = ""; next }
  /^@@ /        { match($0, /\+[0-9]+/); line = substr($0, RSTART + 1, RLENGTH - 1) + 0; next }
  /^\+/         { print file "\t" line "\t" substr($0, 2); line++ }
' > "$tmp"
status=0
scan() {
  name="$1"; pattern="$2"
  hits=$(grep -nP -- "$pattern" "$tmp" | cut -d: -f1 | while read -r n; do sed -n "${n}p" "$tmp" | cut -f1,2; done | sort -u)
  if [ -n "$hits" ]; then
    status=1
    printf '%s\n' "$hits" | while IFS="$(printf '\t')" read -r f l; do printf 'MATCH %-28s %s:%s\n' "$name" "$f" "$l"; done
  fi
}
scan private-key-block     '-----BEGIN [A-Z ]*PRIVATE KEY-----'
scan aws-key-id            '\b(?:AKIA|ASIA)[0-9A-Z]{16}\b'
scan github-token          '\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{22,})'
scan openai-or-anthropic   '\bsk-(?:ant-)?[A-Za-z0-9_-]{24,}'
scan slack-token           '\bxox[abprs]-[A-Za-z0-9-]{10,}'
scan google-api-key        '\bAIza[0-9A-Za-z_-]{35}\b'
scan jwt                   '\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}'
scan url-with-password     '\b[a-z][a-z0-9+.-]*://[^/\s:@"'"'"'`]+:[^/\s@"'"'"'`]{3,}@[^\s"'"'"'`]+'
scan quoted-secret-assign  '(?i)(?:password|passwd|secret|token|api[_-]?key|private[_-]?key)["'"'"']?\s*[:=]\s*["'"'"'][A-Za-z0-9/+_=-]{16,}["'"'"']'
scan long-hex-40-or-more   '\b[0-9a-fA-F]{40,}\b'
scan long-base64-60        '(?<![A-Za-z0-9+/_-])[A-Za-z0-9+/]{60,}={0,2}(?![A-Za-z0-9+/_-])'
# Files that must never be added.
git diff --name-only --diff-filter=AR "$range" | grep -Ei '(^|/)(\.env(\..*)?|id_[a-z0-9]+|[^/]*\.(pem|key|p12|pfx|jks|keystore|kdbx|sqlite3?|db|bin|exe|so|dylib|tar|tgz|gz|zip))$' | grep -v '\.env\.example$' | while read -r f; do printf 'FILE  %-28s %s\n' suspicious-file "$f"; done
if [ "$status" -eq 0 ]; then echo "secretscan: no pattern matched in the added lines of $range ($(wc -l < "$tmp") added lines)"; fi
exit "$status"
