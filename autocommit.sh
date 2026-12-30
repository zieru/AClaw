#!/usr/bin/env bash
set -euo pipefail

# Auto commit, version tag increment, and push (Linux/macOS counterpart of auto_commit.bat).
# Usage:
#   ./autocommit.sh                 # interactive commit message prompt
#   ./autocommit.sh "pesan commit"  # non-interactive commit message
#   SKIP_PUSH=1 ./autocommit.sh ... # commit + tag locally without pushing

echo "========================================"
echo "Auto Commit, Version Increment, and Push"
echo "========================================"

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    echo "❌ Bukan repository git." >&2
    exit 1
fi

COMMIT_MSG="${1:-}"
if [[ -z "$COMMIT_MSG" ]]; then
    read -r -p "Masukkan pesan commit (tekan Enter untuk menggunakan waktu saat ini): " COMMIT_MSG
fi
if [[ -z "$COMMIT_MSG" ]]; then
    COMMIT_MSG="Auto commit: $(date '+%Y-%m-%d %H:%M:%S')"
fi

echo
echo "[1/4] Menambahkan file yang berubah (git add .)..."
git add .

if git diff --cached --quiet; then
    echo "ℹ️  Tidak ada perubahan untuk di-commit."
else
    echo
    echo "[2/4] Melakukan commit..."
    git commit -m "$COMMIT_MSG"
fi

echo
echo "[3/4] Mengambil versi tag terakhir dari remote dan lokal..."
# Sinkronkan tag dari remote (best-effort; tetap lanjut offline).
git fetch --tags --force origin >/dev/null 2>&1 || true

# Kumpulkan semua tag lokal + remote, buang suffix ^{} dan deduplicate.
ALL_TAGS="$(
    {
        git tag -l
        git ls-remote --tags origin 2>/dev/null | awk '{print $2}' | awk '{sub(/^refs\/tags\//, ""); sub(/\^\{\}$/, ""); print}' || true
    } | sed '/^$/d' | sort -u
)"

CURRENT_TAG=""
NEW_TAG=""
MAX_VER=""
MAX_MAJOR=0
MAX_MINOR=0
MAX_BUILD=0

# Cari versi semver tertinggi dari daftar tag (format vX.Y.Z atau vX.Y).
while IFS= read -r t; do
    [[ -z "$t" ]] && continue
    clean="${t#v}"
    clean="${clean#.}"
    if [[ "$clean" =~ ^([0-9]+)\.([0-9]+)(\.([0-9]+))? ]]; then
        major="${BASH_REMATCH[1]}"
        minor="${BASH_REMATCH[2]}"
        build="${BASH_REMATCH[4]:-0}"
        # Bandingkan secara numerik.
        if (( major > MAX_MAJOR )) || \
           (( major == MAX_MAJOR && minor > MAX_MINOR )) || \
           (( major == MAX_MAJOR && minor == MAX_MINOR && build > MAX_BUILD )); then
            MAX_MAJOR=$major
            MAX_MINOR=$minor
            MAX_BUILD=$build
        fi
    fi
done <<< "$ALL_TAGS"

if (( MAX_MAJOR == 0 && MAX_MINOR == 0 && MAX_BUILD == 0 )); then
    # Fallback sama seperti versi PowerShell (v1.5.181 -> v1.5.182).
    MAX_MAJOR=1
    MAX_MINOR=5
    MAX_BUILD=181
fi

CURRENT_TAG="v${MAX_MAJOR}.${MAX_MINOR}.${MAX_BUILD}"
NEXT_BUILD=$((MAX_BUILD + 1))
NEW_TAG="v${MAX_MAJOR}.${MAX_MINOR}.${NEXT_BUILD}"

# Pastikan tag baru belum dipakai (jika ada, naikkan patch).
while grep -qx "$NEW_TAG" <<< "$ALL_TAGS"; do
    NEXT_BUILD=$((NEXT_BUILD + 1))
    NEW_TAG="v${MAX_MAJOR}.${MAX_MINOR}.${NEXT_BUILD}"
done

echo "Tag tertinggi saat ini : ${CURRENT_TAG}"
echo "Tag baru yang dibuat   : ${NEW_TAG}"

git tag "$NEW_TAG"

if [[ "${SKIP_PUSH:-0}" == "1" ]]; then
    echo
    echo "⏭️  SKIP_PUSH=1 diset, commit dan tag dibuat lokal tanpa push."
    exit 0
fi

echo
echo "[4/4] Mendorong kode dan tag ke GitHub..."
GIT_PUSH=(git)
if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
    # Pakai kredensial GitHub CLI bila tersedia (remote HTTPS + gh auth).
    GIT_PUSH=(git -c credential.helper= -c credential.helper='!gh auth git-credential')
fi
"${GIT_PUSH[@]}" push origin HEAD
"${GIT_PUSH[@]}" push origin "$NEW_TAG"

echo
echo "========================================"
echo "Selesai: Kode dan tag (${NEW_TAG}) berhasil di-push."
echo "========================================"
