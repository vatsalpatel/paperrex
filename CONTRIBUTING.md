# Contributing

Bug reports and small fixes are welcome. For anything bigger, open an issue first. I might already have a reason for how it works now, and most of those reasons are in [SPEC.md](SPEC.md).

## Reporting a bug

Include the output of these:

```sh
prx version
prx doctor
prx daemon --dry-run
```

The dry run prints every Claude it sees and why it would or wouldn't nap. It changes nothing and keeps running until you press Ctrl-C. The last two can show your tab names and folder paths, so take out what you don't want to share.

The bugs I care about most are the ones where `prx` napped a tab it should have left alone, or where a conversation didn't come back.

## Running it from source

You need Go 1.27 or newer.

```sh
go build -o bin/prx ./cmd/prx
./bin/prx daemon --dry-run
```

Stick to `--dry-run` until you trust your change. Without it, the daemon quits real Claudes in your real tabs.

## Tests

```sh
go test -short ./...   # a few seconds, doesn't need Rex
go test ./...          # needs rex on your PATH
```

The full run starts throwaway Rex servers with a fake `claude`, so it never touches your tabs and doesn't use your Claude plan. If `rex` isn't on your PATH, those tests are skipped and the run still passes. `go test -v ./internal/napper` shows whether that happened.

There's no CI. Please run the full tests yourself before you open a pull request, along with `gofmt -l .` and `go vet ./...`.

## Rules for changes

- **If `prx` isn't sure, it doesn't nap.** A tab that stays awake costs some memory. A wrong nap can cost somebody their work.
- **A new reason to nap or not to nap needs a test.** The rules are in `internal/napper/rules.go`, and the tests next to them are short.
- **Tests only talk to a throwaway server.** `newWorld` in `internal/napper/e2e_test.go` sets one up and refuses commands to any other.
- **Made-up test data only.** Don't paste from real conversations or from `~/.claude`.
- **Update `SPEC.md`** when you change how something behaves.

Code that knows about Claude Code belongs in `internal/claude`. The rest goes through the interface in `internal/agent`.
