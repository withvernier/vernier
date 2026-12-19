#!/bin/sh
# Exercise real build entry points with a partial install, without touching the checkout.
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM
mkdir -p "$tmp/mk" "$tmp/scripts" "$tmp/web/node_modules/.bin"
# The UI suite reads repository documentation alongside web/.
ln -s "$PWD/docs" "$tmp/docs"
ln -s "$PWD/skills" "$tmp/skills"
cp Makefile "$tmp/"
cp mk/test.mk "$tmp/mk/"
cp scripts/check-ui-build.sh "$tmp/scripts/"
(cd web && tar --exclude=node_modules -cf - .) | tar -xf - -C "$tmp/web"

make -C "$tmp" web-build
# Keep the executable directory and the other packages, as after a branch change.
mv "$tmp/web/node_modules/react" "$tmp/missing-react"
sh "$tmp/scripts/check-ui-build.sh" --ui
test ! -e "$tmp/web/node_modules/react"
make -C "$tmp" test-web
test -s "$tmp/web/node_modules/react/package.json"
cmp web/bun.lock "$tmp/web/bun.lock"
