# Host a Gitbox domain

For a home server, expose the **read-only listener**. Keep the editor, admin
pages, Git pushes, private clones, Git LFS and GitHub connection on the
private service. A public website is optional. Nothing below requires
changing the primary URL, repository storage or Sol identity.

## Prepare the host

1. Back up the existing data directory and verify a restore to a separate
   location. Check which repositories have **public** visibility. Review
   their full object stores (including prior fork submissions, deleted history and imported refs), issues, pull requests, release assets, and author
   email addresses before making them reachable. Previously public repos
   will also be visible. For repositories that ever held sensitive material, use a separate reviewed clean export. Hidden refs alone cannot keep Git objects confidential. Copies already cloned cannot be recalled.
2. Use a dedicated hostname, such as `git.apv.cool`. Choose the
   Sol gateway (preferred), [Cloudflare Tunnel](TUNNEL.md) or Caddy on the same machine. Keep the upstream HTTP
   listener on loopback. Keep all other services private and use a separate
   hostname for authenticated access. Disable shared caching and request
   logging of URLs, cookies, credentials and bodies. Apply resource limits
   to the service and rate limits at the edge. Monitor disk and bandwidth.
3. Set `DATA` to the existing Gitbox data directory. Use the installed
   `ritbox` binary and the service account that owns that directory.
   Stop the instance before changing its configuration. Record the previous
   values for rollback. Do not start two processes on the same store.

## Enable the public listener

Run locally, substituting your own URL. Then restart the existing instance.

```sh
ritbox admin -data "$DATA" config \
  -public-http 127.0.0.1:8091 -public-url https://git.apv.cool
```

For a temporary standalone test with a separate data directory use
`ritbox serve -data "$TEST_DATA" -http 127.0.0.1:8082 -public-http 127.0.0.1:8091 -public-url https://git.apv.cool`.
Use a root HTTPS origin without a path, credentials, query or fragment.
The proxy must preserve the original Host including a non-default port.
Gitbox checks that Host and ignores forwarded host, scheme and identity
headers. Verify the origin privately before exposing anything.

```sh
curl -i -H 'Host: git.apv.cool' http://127.0.0.1:8091/
curl -i -H 'Host: git.apv.cool' http://127.0.0.1:8091/-/admin
```

Expect 200 and 404 respectively. Public clients get no login or session.
Gitbox rejects Authorization and Gitbox session cookies. Only Git's
upload-pack service can receive a POST here. Public Git LFS downloads are
unavailable. For signed release downloads, initialize the release key
through the private service first and back it up. The public listener
cannot initialize the key.

## Sol gateway and reverse proxy contract

Prefer the Sol gateway when available. This describes the interface only.
No gateway build, DNS authorization or live route is assumed. Keep it
disabled until the gateway passes the checks below.

* Terminate trusted HTTPS for the exact hostname, for example `git.apv.cool`.
  Use a private outbound tunnel to a same-host connector, with no inbound
  router rule. Forward only to `http://127.0.0.1:8091`. Pin Host to the
  configured external authority. No wildcard, path prefix, automatic fallback,
  generic Sol service discovery or access to other ports on this route.
* Preserve path, query and Git-Protocol. Stream Git RPC bodies and responses
  unchanged. Allow GET and HEAD, plus POST only for the public repository
  `/<repo>.git/git-upload-pack` operation. Deny credentialed requests.
  Strip untrusted identity and forwarding headers, avoid shared caches and
  response transformations, rate-limit requests and bound upstream latency.
* The app admits at most eight concurrent read-only requests and limits Git
  fetch request bodies to 10 MiB. Apply host CPU, disk and memory limits as
  well. Proxy operators with TLS termination can inspect requests and content.
  Review all previously public repositories before enabling the route.
  Withdraw it before changing listeners or restoring a backup.

## Caddy with automatic TLS

Use [Caddyfile.example](Caddyfile.example) with your own hostname and
read-only port. Validate with `caddy validate --config Caddyfile.example --adapter caddyfile`.
The example preserves Host on the [HTTP upstream](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy).
Keep Caddy's admin API private. Only after the owner approves public exposure,
point DNS at the proxy, allow TCP 80 and 443 to Caddy only, and activate the
site using the host's Caddy service. Verify both A and AAAA routing and keep
Caddy's [automatic HTTPS](https://caddyserver.com/docs/automatic-https)
certificate storage persistent. Do not forward port 8091, the private
service port or the Sol control port. A tunnel has different prerequisites.

## Verify and roll back

From a clean client, verify the TLS certificate and public listing. Check
that the Clone action uses the canonical HTTPS URL. Replace `example` with
a disposable public repository and `private-example` with a private fixture.

```sh
git clone https://git.apv.cool/example.git
curl -i https://git.apv.cool/private-example
curl -i https://git.apv.cool/-/login
curl -i 'https://git.apv.cool/example.git/info/refs?service=git-receive-pack'
```

All three HTTP checks should return 404. Do not send real credentials or
pushes to test the public endpoint. Verify private pushes separately through
Sol. If any check fails, withdraw the proxy route first. To disable the
public listener, stop the instance, run the following and restart.

```sh
ritbox admin -data "$DATA" config -public-http '' -public-url ''
```

## Authenticated HTTPS on a trusted network

The primary listener offers a full forge, including login, private data and
write access subject to authorization. Keep it behind private network access
controls. For an existing standalone instance using TLS termination on
the same host, configure `-http 127.0.0.1:8082 -url https://forge.example.org`
on `admin ... config`. Use a separate internal TLS proxy site forwarding that
Host to port 8082. Keep existing Solnet remotes on their assigned ports.
Use a repository-scoped Gitbox token as the Git password through a secure
credential helper. Keep tokens out of URLs. Browser cookies are marked Secure
for the configured HTTPS origin. GitHub connection changes still require
the owner through Sol or direct HTTPS. Forwarded headers never grant this
permission. Never point the public tunnel at this primary listener.
