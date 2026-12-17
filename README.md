# go-udpxy

An independent Go implementation of the udpxy multicast-to-HTTP proxy.
Licensed under the [MIT License](LICENSE).

## Development

Use the latest stable Go release (see [go.mod](go.mod)). Run these checks before submitting changes.

```sh
gofmt -l .
go vet ./...
go test -race ./...
go build ./...
```

## Contributing

Open an issue before starting any feature, bug investigation or fix. Include
the expected behavior and a way to verify it. Use English for issue and PR
titles, descriptions, commit messages and documentation.

Create a branch named `issue-<number>-<topic>`. Normally each PR closes
one issue. Put `Closes #123` on its own line in the PR description and
describe the change and test results. Explain any extra linked issues.
For stacked changes, retarget each PR to main after its prerequisite merges.

Use current stable releases of Go, dependencies and GitHub Actions. Check
upstream releases before updating pins and rerun the checks above.
