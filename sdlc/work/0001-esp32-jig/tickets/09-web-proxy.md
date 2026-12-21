# 09: Web proxy to the board

Status: todo
Blocked by: 08
Type: feature

## What to build

A browser on the agent's machine opens the board's web pages through the jig, including WebSockets. It uses the browser's normal proxy settings,
with the run ID as user name and the token as password.

The proxy listens on its own port, on Ethernet only. It uses the destination rule from ticket 08. The test firmware's web server gains a page
with a WebSocket.

## Acceptance criteria

- [ ] Headless Chromium run by Playwright on this machine opens the board's page, submits a form and exchanges WebSocket messages (R34).
- [ ] A wrong token, or a run that does not hold the jig, is refused. Open connections close when the run ends or expires (R34, R23).
- [ ] Any destination outside the test WiFi is refused, including the Pi's own addresses, `localhost` and names that resolve to them (R34, R15).
- [ ] The address that was checked is the address connected to, so a second DNS answer cannot change it (R34).
- [ ] Each request or connection is on the timeline, without credentials (R34, N6).
- [ ] Proxy traffic renews the hold (R23).
- [ ] The proxy login is never passed on to the board (N6).

## Proof

HTTP seam: a Go client using the proxy against a local web server, including hostile destinations. On the Pi: the Playwright run against the board. First red test: a destination on the Ethernet network is refused.
