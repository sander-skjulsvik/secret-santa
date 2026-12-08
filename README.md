# secret-santa

A small Secret Santa site. The organiser adds people and couples, draws names, and sends each person a personal link. The link shows who they give a gift to, and nothing else.

- **One loop:** everyone is put in a single random loop, and each person gives to the next. Nobody draws themselves, no two people draw each other, and partners never draw each other. Every valid loop is equally likely.
- **No accounts for participants:** each person gets a personal link with a 128-bit random token. Only a hash of it is stored, so a link is shown once, when it's made; a lost link is replaced with a new one, and the old one stops working.
- **The organiser can take part:** the admin pages never show who drew whom, only how many people have looked.
- **Safe in link previews:** a participant's page shows their pick only after they press a button, so a chat app's link preview can't give it away.
- **Undo:** the organiser can undo a draw to change the group (someone drops out) and draw again. Links keep working.

Pure Go, server-rendered HTML, plain CSS, no JavaScript. Data is kept in one SQLite file.

## Try it

```bash
make dev        # or: go run ./cmd/devserver
```

This prints the admin URL and a link for each of six made-up people. Data is thrown away on exit.

## Run it

```bash
docker run -p 8080:8080 -v santa-data:/data \
  -e BASE_URL=https://santa.example.com \
  -e DB_PATH=/data/santa.db \
  -e ADMIN_USERS=organiser \
  ghcr.io/sander-skjulsvik/secret-santa:latest
```

| Variable | Required | Meaning |
|----------|----------|---------|
| `BASE_URL` | yes | The site's public address, used to build links |
| `DB_PATH` | yes | The SQLite file |
| `ADMIN_USERS` | yes | Comma-separated usernames allowed on `/admin` |
| `ADMIN_HEADER` | no | The header carrying the logged-in username. Default `X-authentik-username` |
| `LISTEN_ADDR` | no | Default `:8080` |

### The reverse proxy must protect `/admin`

The app has no login of its own. `/admin` trusts the username in `ADMIN_HEADER`, so the reverse proxy in front of it **must**:

1. Log the user in on `/admin` and everything under it, and set `ADMIN_HEADER` to their username. For example, Traefik's `forwardAuth` with authentik.
2. **Remove `ADMIN_HEADER` from every other request**, so nobody can send their own. Otherwise anyone could get in by setting the header. With Traefik, a `headers` middleware with `customRequestHeaders: {X-authentik-username: ""}` on the non-admin route does this.
3. Be the only way to reach the app.

The app also accepts only a single value of the header, refuses cross-site form posts, and sends `Referrer-Policy: no-referrer` so links never leak to other sites.

## Releases

Publishing a GitHub release builds and pushes `ghcr.io/sander-skjulsvik/secret-santa:<tag>`, and `:latest` unless it's a pre-release.

`make release` creates the next `vX.Y.Z`; `make test-release` makes a pre-release image without moving `:latest`. See [.github/workflows/README.md](.github/workflows/README.md).

## Licence

Apache-2.0, see [LICENSE](LICENSE).
