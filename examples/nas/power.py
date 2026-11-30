#!/usr/bin/env python3
"""Emit newline-delimited JSON for a local NAS power panel."""
import argparse
import ipaddress
import json
import re
import socket
import subprocess
import time


def load_settings(path):
    with open(path, encoding="utf-8") as config:
        settings = json.load(config)
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", settings["ssh_alias"]):
        raise ValueError("use a dedicated SSH config alias")
    for field in ("address", "broadcast"):
        settings[field] = str(ipaddress.IPv4Address(settings[field]))
    if not re.fullmatch(r"(?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}", settings["mac"]):
        raise ValueError("invalid wired MAC address")
    return settings


def reachability(address):
    online = []
    for port in (22, 445):
        try:
            with socket.create_connection((address, port), timeout=1):
                online.append(port)
        except OSError:
            pass
    return online


def send_wake(settings):
    mac = bytes.fromhex(settings["mac"].replace(":", ""))
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        sock.sendto(b"\xff" * 6 + mac * 16, (settings["broadcast"], 9))


def send_shutdown(settings):
    subprocess.run(
        ["ssh", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes",
         "-oConnectTimeout=5", settings["ssh_alias"], "shutdown.exe /s /t 0"],
        check=True, timeout=12, stdout=subprocess.DEVNULL,
    )


def operate(settings, action, emit, probe=reachability, wake=send_wake, shutdown=send_shutdown):
    address = settings["address"]
    before = probe(address)
    if action == "status":
        emit("online" if before else "unreachable", ports=before)
        return
    if action == "on" and before:
        emit("online", ports=before)
        return
    if action == "off" and 22 not in before:
        emit("not_dispatched", reason="SSH is unreachable")
        return

    try:
        (wake if action == "on" else shutdown)(settings)
    except (OSError, subprocess.SubprocessError):
        emit("dispatch_unconfirmed")
        return
    emit("dispatched", target=action)

    deadline = time.monotonic() + 90
    unavailable = 0
    while time.monotonic() < deadline:
        ports = probe(address)
        if action == "on" and ports:
            emit("online", ports=ports)
            return
        unavailable = unavailable + 1 if not ports else 0
        if action == "off" and unavailable == 3:
            emit("offline", ports=[])
            return
        time.sleep(2)
    emit("unconfirmed", target=action)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("config")
    parser.add_argument("action", choices=("status", "on", "off"))
    args = parser.parse_args()

    def emit(state, **details):
        print(json.dumps({"state": state, **details}), flush=True)

    operate(load_settings(args.config), args.action, emit)


if __name__ == "__main__":
    main()
