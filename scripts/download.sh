#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
YAML="$SCRIPT_DIR/../models.yaml"

download_model() {
    local name="$1"
    local repo include download_dir
    repo=$(yq -r ".models[] | select(.name == \"$name\") | .repo" "$YAML")
    include=$(yq -r ".models[] | select(.name == \"$name\") | .include" "$YAML")
    # download_dir is for repos that keep quants in subfolders: hf recreates
    # the subfolder below it, so it is the parent of local_dir
    download_dir=$(yq -r ".models[] | select(.name == \"$name\") | .download_dir // .local_dir" "$YAML")
    download_dir="${download_dir/#\~/$HOME}"

    echo "Downloading $name from $repo ..."
    hf download "$repo" --include "$include" --local-dir "$download_dir"
}

if [[ $# -gt 0 ]]; then
    download_model "$1"
else
    count=$(yq '.models | length' "$YAML")
    for i in $(seq 0 $((count - 1))); do
        download_model "$(yq -r ".models[$i].name" "$YAML")"
    done
fi
