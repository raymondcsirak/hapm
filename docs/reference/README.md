# Reference config

A working example of the files HAPM should generate. It is hand-written and will become the first golden-file test for the renderer.

It was loaded in HAProxy 3.4.0, with ports and paths changed for the test. Each route below was requested and behaved as listed.

| Request | Result |
|---|---|
| `https://app.example.test` | TLS terminated, balanced across two upstreams |
| `https://a.wild.example.test` | Matches `*.wild.example.test` |
| `https://pass.example.test` | Passed through; the upstream's own certificate is served |
| `http://app.example.test/x` | 308 to HTTPS |
| `http://app.example.test/.well-known/acme-challenge/…` | Answered by HAPM |
| Same path on a host HAPM does not manage | Not intercepted |
| Unknown host | 404 |
| Client sends its own `X-Forwarded-For` | Replaced with the real address |

To check it yourself, create `/run/hapm`, put PEM files at the paths in `certs.list`, and run:

```sh
haproxy -c -f docs/reference/haproxy.cfg
```
