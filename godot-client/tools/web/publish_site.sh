#!/usr/bin/env bash
# Publishes the website (web/) to the GitHub Pages site of the eldmark-game organization.
#
# The site lives in the web/ folder of this repository. It is also published from the main
# repository itself, at https://luisbh-dev.github.io/Eldmark/, by the Pages workflow
# (.github/workflows/pages.yml), on every push to main that touches web/.
#
# The canonical address is https://eldmark-game.github.io/: eldmark-game.github.io is the user site
# of the eldmark-game organization, so the website is the whole root of the
# eldmark-game/eldmark-game.github.io repository. This script mirrors web/ there.
#
# Usage, from any folder:
#   tools/web/publish_site.sh [--dry-run] [--remote <url>]
#
#   --dry-run       print what would be pushed without pushing it
#   --remote <url>  repository to publish to (default: the eldmark-game organization site)
#
# Why not "git subtree push": the remote main branch has a commit of its own (the one GitHub
# creates with the repository), so a subtree push is rejected as not fast-forward. This script
# splits web/ into its own history and creates a commit whose tree is the one of the split and
# whose parents are the split and the remote main: the push is then a plain fast-forward, with
# nothing forced and no branch deleted. The local branch site-split holds the split history.
#
# Requirements: git 2.7 or newer (git subtree) and a GitHub credential with write access to the
# eldmark-game organization (for example "gh auth login").
#
# Exit codes: 0 success, 1 failure.
set -euo pipefail

REMOTE="https://github.com/eldmark-game/eldmark-game.github.io"
BRANCH="main"
DRY_RUN=0

usage() {
	echo "usage: tools/web/publish_site.sh [--dry-run] [--remote <url>]" >&2
}

while [ $# -gt 0 ]; do
	case "$1" in
		--dry-run)
			DRY_RUN=1
			shift
			;;
		--remote)
			if [ $# -lt 2 ]; then
				usage
				exit 1
			fi
			REMOTE="$2"
			shift 2
			;;
		-h | --help)
			usage
			exit 0
			;;
		*)
			echo "unknown option: $1" >&2
			usage
			exit 1
			;;
	esac
done

# The root of the repository, so the script can be run from any folder.
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

if [ ! -d web ]; then
	echo "error: web/ not found in $ROOT" >&2
	exit 1
fi

echo "Splitting web/ into its own history..."
git subtree split --prefix=web -b site-split

echo "Fetching $REMOTE $BRANCH..."
git fetch --quiet "$REMOTE" "$BRANCH"
remote_head="$(git rev-parse FETCH_HEAD)"
split_head="$(git rev-parse site-split)"
remote_tree="$(git rev-parse "$remote_head^{tree}")"
split_tree="$(git rev-parse "$split_head^{tree}")"

if [ "$remote_tree" = "$split_tree" ]; then
	echo "Nothing to publish: $REMOTE already has the same content ($split_head)."
	exit 0
fi

# A commit with the tree of the split (the site at the root of the repository) and two parents:
# the split history and the current remote main, so that the push is a fast-forward.
commit="$(git commit-tree "$split_tree" -p "$split_head" -p "$remote_head" \
	-m "Web: publish the site at eldmark-game.github.io")"

echo "Commit: $commit"
echo "Tree:   $split_tree"

if [ "$DRY_RUN" -eq 1 ]; then
	echo "Dry run: would push $commit to $REMOTE $BRANCH."
	exit 0
fi

git push "$REMOTE" "$commit:refs/heads/$BRANCH"
echo "Published. The site is live a minute later at https://eldmark-game.github.io/."
