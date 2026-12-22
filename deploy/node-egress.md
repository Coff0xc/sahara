# Distributed node egress boundary

`compose.node.yaml` joins the HTTP, SSH, optional public-AI and optional Agent
services to dedicated bridges. The host nftables table `sahara_node_egress`
allows new connections from either bridge only to one pinned hub IP and TCP
port. It drops bridge access to host services, all other egress, and bridge to
bridge traffic. IPv4 and IPv6 packets pass through the same `inet` table. The
only forwarded inbound packets allowed by this table are DNAT connections to
the decoy ports inside the containers: 8080, 2222, 9084 and 9090. The host's
own firewall still decides which public interfaces can reach published ports.

## Pin the hub and Agent bridge

Use the same host name in the node's `TRAP_CONTROL_URL` and `TRAP_HUB_HOST`.
Compose writes a static `extra_hosts` mapping from that name to `TRAP_HUB_IP`,
so the container does not need recursive DNS to reach the hub. TLS continues to
validate the host name in `TRAP_CONTROL_URL`. The node firewall's
`SAHARA_NODE_HUB_IP` and `SAHARA_NODE_HUB_PORT` must match the address and port
in this mapping and URL. Do not use a rotating DNS answer for the hub.

Check that the Agent subnet does not overlap any host, VPN, Docker or hub
network. The default is `172.30.82.0/24`; its default bridge gateway is
`172.30.82.1`. The Agent listener accepts local loopback clients and this exact
gateway address only, while Docker publishes its port on host loopback. The
container listens on port `9090`; `TRAP_AGENT_PORT` selects the host's published
loopback port. The public decoy bind defaults to loopback; set
`TRAP_PUBLIC_BIND=0.0.0.0` only
when the host firewall is ready to expose the decoys.

The default bridge and Docker network names assume one node Compose project on
the host. A dedicated node VM is the production layout. If a lab runs multiple
projects on one host, give each project distinct `TRAP_NODE_EGRESS_NETWORK`,
`TRAP_NODE_EGRESS_BRIDGE`, `TRAP_AGENT_EGRESS_NETWORK`,
`TRAP_AGENT_EGRESS_BRIDGE`, and Agent subnet/gateway values; include every
bridge interface in `SAHARA_NODE_BRIDGES` before starting those projects. Linux
bridge names must be unique and no longer than 15 characters.

Compose interpolation values can live in a non-secret deployment file passed
with `--env-file`:

```dotenv
TRAP_HUB_HOST=hub.example.internal
TRAP_HUB_IP=192.0.2.10
TRAP_AGENT_SUBNET=172.30.82.0/24
TRAP_AGENT_GATEWAY=172.30.82.1
TRAP_PUBLIC_BIND=0.0.0.0
```

Keep `TRAP_CONTROL_URL=https://hub.example.internal:9443` in the protected
`node.env`, and use the same IP and port in the host policy file. A hub URL
using a literal IP requires a certificate with that IP in its subjectAltName.

## Install the host policy before starting node containers

On the dedicated Linux node host, install the reviewed release's
`apply-node-egress.py` at `/opt/sahara/deploy/apply-node-egress.py`, and install
`sahara-node-egress.service` at
`/etc/systemd/system/sahara-node-egress.service`. Create
`/etc/sahara/node-egress.env` as root with mode `0600`:

```dotenv
SAHARA_NODE_HUB_IP=192.0.2.10
SAHARA_NODE_HUB_PORT=9443
SAHARA_NODE_BRIDGES=br-sah-node,br-sah-agent
```

Install `docker-node-egress.conf` as
`/etc/systemd/system/docker.service.d/sahara-node-egress.conf`, then load and
start the policy before starting Compose:

```sh
sudo install -d -m 0755 /etc/systemd/system/docker.service.d
sudo systemctl daemon-reload
sudo systemctl enable --now sahara-node-egress.service
sudo nft list table inet sahara_node_egress
sudo docker compose --env-file node-compose.env -f deploy/compose.node.yaml config --quiet
sudo docker compose --env-file node-compose.env -f deploy/compose.node.yaml up -d --wait
```

`--check` and apply are performed as one nftables transaction, so a syntax or
validation error leaves the previous policy in place. Docker declares a
`Requires` dependency on this unit; future daemon starts fail closed if policy
installation fails. Do not stop or disable the policy unit while node
containers are running.

The Compose networks set their resolver to container loopback and pin the hub
name through `/etc/hosts`; other DNS lookups should fail. Verify this on the
target Docker/Linux version with the node egress acceptance script because
Docker's embedded resolver behavior is part of the host networking stack.

## Acceptance

Run `eval/deploy-acceptance/08-node-egress.sh` on the Linux node with a
known-live arbitrary IPv4 URL, a known-live IPv6 URL, an unmapped known-live
DNS name, and a host service probe that is reachable from the host. The script
requires the HTTP and terminal containers; Agent and public-AI containers are
checked when their names are supplied. It expects healthy local sensors to
show recent control-plane synchronization, rejects arbitrary network access,
and expects the unmapped hostname to fail DNS resolution. Also run the existing
external SSH/HTTP acceptance from a separate host. A skipped step (exit 77) is
pending, never a pass.

The policy restricts these two bridge networks. It does not constrain host
processes, Docker image pulls, other Docker bridges, or operator changes to the
node networks. Use a dedicated VM and the host/upstream ingress firewall as
separate boundaries.
