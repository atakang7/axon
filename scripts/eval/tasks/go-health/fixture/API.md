# API

| Method | Path | Returns |
|---|---|---|
| GET | /api/v1/items | `{"items": [Item]}` |
| GET | /api/v1/items/{i} | `Item`, or 404 `{"error": "not found"}` |
