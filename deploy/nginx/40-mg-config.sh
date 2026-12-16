#!/bin/sh
# Generate nginx config with the container's actual DNS resolver address
# (Docker uses 127.0.0.11, podman/aardvark uses the network gateway IP).
set -eu

TEMPLATE=/etc/nginx/mg/default.conf.template
TARGET=/etc/nginx/conf.d/default.conf
RESOLVER="$(awk '/^[[:space:]]*nameserver[[:space:]]/ {print $2; exit}' /etc/resolv.conf 2>/dev/null || true)"

if [ -n "$RESOLVER" ]; then
  # IPv6 nameservers contain ':' and must be bracketed in nginx resolver syntax.
  case "$RESOLVER" in
    *:*) RESOLVER="[$RESOLVER]" ;;
  esac
else
  RESOLVER="127.0.0.11"
fi

sed "s|__RESOLVER__|${RESOLVER}|g" "$TEMPLATE" > "$TARGET"
