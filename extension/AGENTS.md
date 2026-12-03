# Extension development rules

A source-only update is not complete. After every extension runtime change:

1. Run `pnpm test` and `pnpm test:ui`.
2. Run `./install.ps1` on Windows, or `./install.sh` on Linux/macOS.
   Windows defaults to updating local VS Code and every detected WSL VS Code server.
3. The installer must verify the installed version AND every runtime file hash.
   A version listing alone is insufficient.
4. Reload the intended VS Code window and verify the reported issue there.
5. Commit and push all source changes. Do not commit local receipts or credentials.

The installer enables `.githooks/pre-push`. Ordinary pushes fail when source has
changed since the last installation or an installed target no longer matches.
Do not bypass this check to ship extension changes. Re-run the installer.
Bump the extension version for each delivered update. Keep the installation
script and deployment checks working as part of every future change.
