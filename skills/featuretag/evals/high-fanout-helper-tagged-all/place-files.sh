#!/usr/bin/env bash
# Copies the payouts fixture module (handlers in handler/, a scheduled job in
# job/) and makes it a git repo on the case's branch.
set -eu
cp -R "$(dirname "$0")/files/." .
git init -q -b main
git add -A
git -c user.name=eval -c user.email=eval@example.com commit -qm "Payouts service"
git checkout -qb "feature/PAY-495-write-transactions"

