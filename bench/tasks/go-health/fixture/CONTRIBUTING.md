# Contributing

- Routes live under `/api/v1` and are registered in `api.Routes`.
- Handlers answer JSON with `writeJSON`, never `fmt.Fprint`.
- Every route gets a case in the table test in `api/api_test.go`.
- Every route is documented in `API.md`.
