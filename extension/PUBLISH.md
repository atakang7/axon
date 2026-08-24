# Publish Cortex Agent

The extension already packages as a VSIX. Publishing to the VS Code Marketplace
requires a Marketplace publisher account and an Azure DevOps Personal Access
Token with `Marketplace > Manage` scope.

## 1. Create Publisher

Open:

```text
https://marketplace.visualstudio.com/manage/publishers/
```

Create a publisher and copy its publisher ID.

Then update `package.json`:

```json
"publisher": "your-publisher-id"
```

## 2. Create Token

In Azure DevOps, create a Personal Access Token:

- Organization: all accessible organizations
- Scope: `Marketplace > Manage`

Keep the token private.

## 3. Login

```sh
npx @vscode/vsce login your-publisher-id
```

Paste the token when asked.

## 4. Publish

```sh
npx @vscode/vsce publish --no-dependencies
```

Or upload the VSIX manually from the publisher management page:

```sh
npx @vscode/vsce package --no-dependencies
```

