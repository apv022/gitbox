# Optional Cloudflare Tunnel

Use only after approval. The preferred Sol gateway and the [listener checks](DEPLOY.md)
use the same origin. A tunnel is an alternative if you accept that Cloudflare
terminates visitor TLS, sees public Git traffic and metadata, and controls
edge availability, caching, request limits and timeouts.

1. Check DNS authority first. Porkbun can remain registrar. For a Cloudflare
   [full zone](https://developers.cloudflare.com/dns/zone-setups/full-setup/),
   compare every existing record, including mail and verification records,
   plan DNSSEC migration and rollback, then separately approve any change
   of authoritative nameservers at Porkbun. An eligible Business or Enterprise
   [partial CNAME setup](https://developers.cloudflare.com/dns/zone-setups/partial-setup/)
   keeps existing DNS authority. Follow the zone's TXT verification and
   publish the exact CNAME Cloudflare assigns at the authoritative provider.
   Do not guess a tunnel target, duplicate an existing record or switch NS
   merely to test a local origin.
2. Run the [Gitbox loopback checks](DEPLOY.md). Follow the official
   [Tunnel setup](https://developers.cloudflare.com/tunnel/get-started/)
   for a named, remotely managed tunnel with cloudflared on the same host
   and network namespace as Gitbox. Keep its credential private, restrict
   its service account and allow the necessary outbound connections. No
   inbound router rule is required.
3. Add one published application hostname, for example `git.apv.cool`,
   service type HTTP, destination `127.0.0.1:8091`. Set
   [HTTP Host Header](https://developers.cloudflare.com/tunnel/reference/origin-parameters/)
   to that exact hostname. Match the Gitbox `-public-url` HTTPS origin.
   Check the DNS record created by the dashboard for a full zone or follow
   the partial-zone flow above. Require HTTPS at the edge, verify the
   certificate, bypass all edge caching on this hostname and keep unlisted
   hosts unrouted. Avoid wildcard access, HTML challenges for Git RPC,
   and routing to the primary, Sol or admin ports.
4. Apply the postflight checks and rollback in DEPLOY.md. Git fetch needs
   POST to git-upload-pack. Gitbox limits these requests to 10 MiB.
   Cloudflare's [request body limits](https://developers.cloudflare.com/support/troubleshooting/http-status-codes/4xx-client-error/error-413/)
   are typically 100 MB for Free/Pro and 200 MB for Business, with
   plan-specific Enterprise limits. Settings can reduce them further.
   These limits concern uploads, not the size of a clone response.
   Long pack generation can still time out. Use Solnet for large or
   sensitive transfers, LFS and all pushes. Withdraw the hostname route
   and associated DNS record before disabling the local listener.
