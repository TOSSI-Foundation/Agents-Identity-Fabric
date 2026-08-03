#!/usr/bin/env python3
"""End-to-end example: call a tool through the Agent Identity Fabric gateway.

Prerequisites:
  1. Stack up:        make up
  2. Agent provisioned: agents/provisioned/<name>/agent.env exists
  3. SDK installed:   pip install -e sdk/python

Run:
  python sdk/python/examples/python_agent.py agents/provisioned/web-searcher/agent.env search_web '{"query": "fabric ca"}'
"""

from __future__ import annotations

import json
import sys

from aif_client import (
    AIFAgent,
    AuthenticationError,
    ConfigError,
    PermissionDeniedError,
    TokenError,
)


def main(argv: list[str]) -> int:
    if len(argv) < 3:
        print(__doc__)
        return 2

    env_path, tool = argv[1], argv[2]
    body = json.loads(argv[3]) if len(argv) > 3 else None

    try:
        with AIFAgent.from_env(env_path) as agent:
            print(f"agent : {agent.did}")
            print(f"scopes: {' '.join(agent.scopes) or '(none)'}")
            print(f"call  : POST /{tool}  body={body}")

            resp = agent.call(tool, body)
            print(f"\n{resp.status_code} OK")
            try:
                print(json.dumps(resp.json(), indent=2))
            except ValueError:
                print(resp.text)

            # These headers prove the gateway ran all five checks and attributed
            # the call to a verified identity before the tool ever saw it.
            for h in ("X-Agent-DID", "X-Human-Sub", "X-Agent-Scope", "X-HLF-Verified"):
                if h in resp.headers:
                    print(f"  {h}: {resp.headers[h]}")
        return 0

    except ConfigError as e:
        print(f"config error: {e}", file=sys.stderr)
    except TokenError as e:
        print(f"token error (is Keycloak up?): {e}", file=sys.stderr)
    except PermissionDeniedError as e:
        print(f"denied by policy (403): {e}", file=sys.stderr)
    except AuthenticationError as e:
        print(f"authentication failed (401): {e}", file=sys.stderr)
    return 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
