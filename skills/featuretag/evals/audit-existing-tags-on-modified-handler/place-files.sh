#!/usr/bin/env bash
# Copies the payouts fixture module and makes it a git repo on the case's
# branch, so the agent can read the Jira key (or see there is none) from git.
set -eu
cp -R "$(dirname "$0")/files/." .
git init -q -b main
git add -A
git -c user.name=eval -c user.email=eval@example.com commit -qm "Payouts service"
BRANCH="feature/BILL-215-invoice-issued-email"
if [ "$BRANCH" != main ]; then git checkout -qb "$BRANCH"; fi
