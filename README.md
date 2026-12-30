# terraform-provider-virtscale

The Terraform and OpenTofu provider for the [VirtScale customer API](https://learn.virtscale.nl). Customers use it to
manage instances, SSH keys, projects, firewalls, VPCs, public IPs and object storage. Use the source
`registry.terraform.io/virtscale/virtscale`, so one lock file serves both CLIs.

## Documentation

- https://wiki.virtscale.nl/
- [Provider pages and guides](docs/index.md), [complete example](examples/complete/main.tf), [releasing](RELEASING.md)
- [Old README](README-old.md): local `dev_overrides`, errors and retries, testing against staging, leftover cleanup

## Work on it

    go build ./...
    go vet ./...
    go generate ./...     # rewrites docs/ from the schemas and examples/
    TF_ACC=1 TF_ACC_TERRAFORM_PATH=$(command -v tofu) TF_ACC_PROVIDER_NAMESPACE=virtscale \
      TF_ACC_PROVIDER_HOST=registry.terraform.io go test ./... -count=1 -v -timeout 30m

## API key scopes

| You use | The key needs |
| ------- | ------------- |
| instances, SSH keys | `compute:write` |
| public IPs, instance firewalls | `network:write` |
| VPCs | `network:write`, and `compute:read` to find the project |
| S3 buckets and access keys | `storage:write` or `write` |
| projects: create, rename, destroy | `write` |
| projects, images, regions, instance types, plans (data sources) | `compute:read` |
| plan and refresh only | `compute:read`, `network:read` |

## Layout

- `internal/`: provider, API client, docs generator and the API contract
- `examples/`: examples, which also feed the docs
- `docs/`: generated, except `docs/guides/`
- `ci/`: the live staging test scripts

## Careful

- A `v*` tag on GitLab is mirrored to GitHub and publishes a release to both registries. Never move or re-push one.
- The repository is mirrored to a public GitHub repository.
- Live tests create and delete real objects. They refuse production unless `VIRTSCALE_LIVE_ALLOW_PRODUCTION=1`.
