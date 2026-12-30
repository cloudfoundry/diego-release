# `go-uaa` [![Go](https://github.com/cloudfoundry/go-uaa/actions/workflows/go.yml/badge.svg)](https://github.com/cloudfoundry/go-uaa/actions/workflows/go.yml) [![Go Reference](https://pkg.go.dev/badge/github.com/cloudfoundry-community/go-uaa.svg)](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa)

### Overview

`go-uaa` is a client library for the [UAA API](https://docs.cloudfoundry.org/api/uaa/).

If you are looking for a pre-built command line tool to interact with UAA, see the [UAA CLI](https://github.com/cloudfoundry/uaa-cli) project. It is built on this library.

### Usage

#### Step 1: Add `go-uaa` As A Dependency
```bash
go get -u github.com/cloudfoundry-community/go-uaa
```

#### Step 2: Construct and Use `uaa.API`

Construct a `uaa.API` by using `uaa.New(target string, authOpt AuthenticationOption, opts ...Option)`:
* The target is the URL of your UAA API (for example, https://uaa.run.pivotal.io); *do not* include `/oauth/token` suffix
* You must choose one authentication method and supply it as the second argument. There are a number of authentication methods available:
  * [`uaa.WithClientCredentials(clientID string, clientSecret string, tokenFormat TokenFormat)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithClientCredentials)
  * [`uaa.WithPasswordCredentials(clientID string, clientSecret string, username string, password string, tokenFormat TokenFormat)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithPasswordCredentials)
  * [`uaa.WithAuthorizationCode(clientID string, clientSecret string, authorizationCode string, tokenFormat TokenFormat, redirectURL *url.URL)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithAuthorizationCode)
  * [`uaa.WithRefreshToken(clientID string, clientSecret string, refreshToken string, tokenFormat TokenFormat)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithRefreshToken)
  * [`uaa.WithToken(token *oauth2.Token)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithToken) (this is the only authentication method that **cannot** automatically refresh the token when it expires)
* You can optionally supply one or more options:
  * [`uaa.WithZoneID(zoneID string)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithZoneID) if you want to specify your own [zone ID](https://docs.cloudfoundry.org/uaa/uaa-concepts.html#iz)
  * [`uaa.WithClient(client *http.Client)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithClient) if you want to specify your own `http.Client`
  * [`uaa.WithSkipSSLValidation(skipSSLValidation bool)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithSkipSSLValidation) if you want to ignore SSL validation issues; this is not recommended, and you should instead ensure you trust the certificate authority that issues the certificates used by UAA
  * [`uaa.WithUserAgent(userAgent string)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithUserAgent) if you want to supply your own user agent for requests to the UAA API
  * [`uaa.WithVerbosity(verbose bool)`](https://pkg.go.dev/github.com/cloudfoundry-community/go-uaa#WithVerbosity) if you want to enable verbose logging

```bash
$ cat main.go
```

```go
package main

import (
	"log"

	uaa "github.com/cloudfoundry-community/go-uaa"
)

func main() {
	// construct the API
	api, err := uaa.New(
		"https://uaa.example.net",
		uaa.WithClientCredentials("client-id", "client-secret", uaa.JSONWebToken),
	)
	if err != nil {
		log.Fatal(err)
	}

	// use the API to fetch a user
	user, err := api.GetUserByUsername("test@example.net", "uaa", "")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Hello, %s\n", user.Name.GivenName)
}
```

### Versioning

* Breaking changes are announced in the release notes associated with each tag.
* You should expect breaking changes until `v1.x.y` releases occur

### Contributing

Pull requests welcome. Run `make all` before submitting. It refreshes stale generated Go files before formatting, testing, and building. To refresh generated files on their own, run `make generate`.

Edit the templates in `generator/` and commit any resulting changes to `generated_*.go`. Run `go generate .` for a full regeneration. Run `make check-generated` to compare a fresh set of generated files with your checkout in a temporary directory. CI runs the same check.

### License

See [LICENSE](LICENSE).
