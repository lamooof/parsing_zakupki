#!/usr/bin/env python3
import argparse
import base64
import ipaddress
import os
from pathlib import Path
import secrets
import shlex
import shutil
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parent
DOMAIN = "tender.airassvet.ru"
REMOTE_DIR = "/root/tender_radar"
IMAGE = "tender_radar:latest"
APP_CONTAINER = "tender_radar"
DB_CONTAINER = "tender_radar_db"
LEGACY_S3_CONTAINER = "tender_radar_s3"
NETWORK = "tender_radar_net"
HOST_PORT = 8103
EIS_ENV_KEYS = ("EIS_TOKEN", "EIS_TOKEN_EXPIRES", "EIS_FROM", "EIS_REGIONS", "EIS_DOCUMENT_TYPES", "EIS_HTTPS_PROXY")


def parse_env(path):
    values = {}
    if not path.exists():
        return values
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key.strip()] = value.strip().strip("\"'")
    return values


class Remote:
    def __init__(self, host, user, port, password):
        self.target = f"{user}@{host}"
        self.port = str(port)
        prefix = ["sshpass", "-e"] if password else []
        self.env = {**os.environ, **({"SSHPASS": password} if password else {})}
        self.ssh = prefix + ["ssh", "-p", self.port, "-o", "StrictHostKeyChecking=accept-new", self.target]
        self.scp = prefix + ["scp", "-P", self.port, "-o", "StrictHostKeyChecking=accept-new"]

    def run(self, command, *, quiet=False, check=True):
        result = subprocess.run(self.ssh + [command], env=self.env, text=True, capture_output=True)
        if check and result.returncode:
            raise RuntimeError(result.stderr.strip() or result.stdout.strip() or f"remote exit {result.returncode}")
        if not quiet and result.stdout.strip():
            print(result.stdout.strip())
        return result.stdout.strip()

    def upload(self, local, remote):
        subprocess.run(self.scp + [str(local), f"{self.target}:{remote}"], env=self.env, check=True)


def local(command):
    print("+", " ".join(shlex.quote(str(part)) for part in command))
    subprocess.run(command, cwd=ROOT, check=True)


def required(values, key):
    value = values.get(key, "")
    if not value:
        raise RuntimeError(f"{key} is required in .env")
    return value


def safe_env(value):
    if "\n" in value or "\r" in value:
        raise RuntimeError("environment values must not contain newlines")
    return value


def runtime_env(values, db_password, monitor_key):
    auth_email = required(values, "AUTH_EMAIL")
    auth_password = required(values, "AUTH_PASSWORD")
    rows = {
        "POSTGRES_DB": "zakupki",
        "POSTGRES_USER": "zakupki",
        "POSTGRES_PASSWORD": db_password,
        "DATABASE_URL": f"postgres://zakupki:{db_password}@{DB_CONTAINER}:5432/zakupki?sslmode=disable",
        "HTTP_ADDR": ":8080",
        "ZAKUPKI_PROXY_ENABLED": values.get("ZAKUPKI_PROXY_ENABLED", "true"),
        "ZAKUPKI_PROXY_SOURCES": values.get("ZAKUPKI_PROXY_SOURCES", ""),
        "ZAKUPKI_PROXY_SEEDS": values.get("ZAKUPKI_PROXY_SEEDS", ""),
        "ZAKUPKI_PROXY_CHECK_TIMEOUT": values.get("ZAKUPKI_PROXY_CHECK_TIMEOUT", "10000"),
        "ZAKUPKI_PROXY_MAX_CANDIDATES": values.get("ZAKUPKI_PROXY_MAX_CANDIDATES", "200"),
        "ZAKUPKI_PROXY_MAX_WORKING": values.get("ZAKUPKI_PROXY_MAX_WORKING", "25"),
        "ZAKUPKI_IGNORE_CERT_ERRORS": "false",
        "ZAKUPKI_DOWNLOAD_DOCUMENTS": "false",
        "ZAKUPKI_DOCUMENTS_DIR": "/app/tender_documents",
        "ZAKUPKI_LOG_LEVEL": "INFO",
        "AUTH_ENABLED": "true",
        "AUTH_PUBLIC_URL": f"https://{DOMAIN}",
        "AUTH_TRUSTED_PROXY_CIDRS": values.get("AUTH_TRUSTED_PROXY_CIDRS", "127.0.0.0/8,::1/128"),
        "AUTH_EMAIL": auth_email,
        "AUTH_PASSWORD": auth_password,
        "AUTH_SESSION_HOURS": values.get("AUTH_SESSION_HOURS", "2160"),
        "AUTH_COOKIE_SECURE": "true",
        "MONITOR_SECRET_KEY": monitor_key,
        "S3_ENDPOINT": required(values, "S3_ENDPOINT"),
        "S3_REGION": values.get("S3_REGION", "ru-1"),
        "S3_ACCESS_KEY": required(values, "S3_ACCESS_KEY"),
        "S3_SECRET_KEY": required(values, "S3_SECRET_KEY"),
        "S3_BUCKET": values.get("S3_BUCKET", "tender-documents"),
        "S3_USE_SSL": values.get("S3_USE_SSL", "true"),
    }
    for key in EIS_ENV_KEYS:
        rows[key] = values.get(key, "")
    return "".join(f"{key}={safe_env(value)}\n" for key, value in rows.items())


def remote_secret(remote, key):
    command = f"test -f {REMOTE_DIR}/.env.runtime && sed -n 's/^{key}=//p' {REMOTE_DIR}/.env.runtime | head -n1 || true"
    return remote.run(command, quiet=True, check=False)


def configure_nginx(remote):
    # Preserve existing Certbot TLS blocks while updating app-owned policies.
    definitions = (ROOT / "deploy" / f"{DOMAIN}.conf").read_text().split("server {", 1)[0]
    form_policy = "map $uri" + definitions.split("map $uri", 1)[1]
    path = f"/etc/nginx/sites-available/{DOMAIN}"
    script = f"""from pathlib import Path
p = Path({path!r})
s = p.read_text()
if 'log_format tender_safe ' not in s:
    s = {definitions!r} + s
elif 'map $uri $tender_form_action' not in s:
    s = {form_policy!r} + s
s = s.replace('access_log /var/log/nginx/tender_airassvet_access.log;', 'access_log /var/log/nginx/tender_airassvet_access.log tender_safe;')
s = s.replace("form-action 'self';", 'form-action $tender_form_action;')
p.write_text(s)
"""
    remote.run("python3 -c " + shlex.quote(script), quiet=True)


def deploy(args):
    values = parse_env(Path(args.env_file))
    password = args.ssh_password or os.environ.get("DEPLOY_SSH_PASSWORD", "") or values.get("DEPLOY_SSH_PASSWORD", "")
    if password and not shutil.which("sshpass"):
        raise RuntimeError("sshpass is required for password authentication")
    remote = Remote(args.host, args.user, args.ssh_port, password)
    remote.run(f"mkdir -p {REMOTE_DIR}", quiet=True)

    remote.run(f"docker network inspect {NETWORK} >/dev/null 2>&1 || docker network create {NETWORK}", quiet=True)
    gateway = remote.run("docker network inspect --format '{{(index .IPAM.Config 0).Gateway}}' " + NETWORK, quiet=True)
    proxy_address = ipaddress.ip_address(gateway)
    values.setdefault("AUTH_TRUSTED_PROXY_CIDRS", f"127.0.0.0/8,::1/128,{proxy_address}/{proxy_address.max_prefixlen}")

    db_password = remote_secret(remote, "POSTGRES_PASSWORD") or secrets.token_hex(24)
    monitor_key = remote_secret(remote, "MONITOR_SECRET_KEY") or base64.b64encode(secrets.token_bytes(32)).decode()
    for key in EIS_ENV_KEYS:
        if key not in values:
            values[key] = remote_secret(remote, key)
    with tempfile.TemporaryDirectory(prefix="tender-deploy-") as tmp:
        tmp = Path(tmp)
        tar_path = tmp / "tender-radar-image.tar"
        env_path = tmp / "runtime.env"
        env_path.write_text(runtime_env(values, db_password, monitor_key), encoding="utf-8")
        os.chmod(env_path, 0o600)

        if args.reuse_runtime:
            binary = tmp / "zakupki-web"
            local(["env", "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "go", "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w", "-o", str(binary), "./cmd/zakupki-web"])
            remote.run(f"docker image tag $(docker inspect --format '{{{{.Image}}}}' {APP_CONTAINER}) tender_radar:runtime-base", quiet=True)
            build_dir = f"{REMOTE_DIR}/build"
            remote.run(f"mkdir -p {build_dir}", quiet=True)
            dockerfile = tmp / "Dockerfile"
            dockerfile.write_text("FROM tender_radar:runtime-base\nCOPY --chmod=755 zakupki-web /usr/local/bin/zakupki-web\n", encoding="utf-8")
            remote.upload(binary, f"{build_dir}/zakupki-web")
            remote.upload(dockerfile, f"{build_dir}/Dockerfile")
            remote.run(f"docker build --pull=false -t {IMAGE} {build_dir}")
        else:
            local(["docker", "build", "-t", IMAGE, "."])
            local(["docker", "save", "-o", str(tar_path), IMAGE])
            remote.upload(tar_path, f"{REMOTE_DIR}/{tar_path.name}")
        remote.upload(env_path, f"{REMOTE_DIR}/.env.runtime.new")
        remote.upload(ROOT / "deploy" / f"{DOMAIN}.conf", f"{REMOTE_DIR}/{DOMAIN}.conf")

        remote.run(f"chmod 600 {REMOTE_DIR}/.env.runtime.new && mv {REMOTE_DIR}/.env.runtime.new {REMOTE_DIR}/.env.runtime", quiet=True)
        if not args.reuse_runtime:
            remote.run(f"docker load -i {REMOTE_DIR}/{tar_path.name}")
        remote.run("docker volume inspect tender_radar_postgres >/dev/null 2>&1 || docker volume create tender_radar_postgres", quiet=True)
        remote.run("docker volume inspect tender_radar_documents >/dev/null 2>&1 || docker volume create tender_radar_documents", quiet=True)
        remote.run(f"docker rm -f {LEGACY_S3_CONTAINER} >/dev/null 2>&1 || true", quiet=True)

        db_exists = remote.run(f"docker container inspect {DB_CONTAINER} >/dev/null 2>&1 && echo yes || true", quiet=True)
        if db_exists != "yes":
            remote.run(
                f"docker run -d --name {DB_CONTAINER} --restart unless-stopped --network {NETWORK} "
                f"--env-file {REMOTE_DIR}/.env.runtime -v tender_radar_postgres:/var/lib/postgresql "
                f"--health-cmd='pg_isready -U zakupki -d zakupki' --health-interval=3s --health-timeout=3s --health-retries=20 postgres:18-alpine"
            )
        else:
            remote.run(f"docker start {DB_CONTAINER} >/dev/null || true", quiet=True)

        remote.run(
            f"for i in $(seq 1 30); do [ \"$(docker inspect -f '{{{{.State.Health.Status}}}}' {DB_CONTAINER} 2>/dev/null)\" = healthy ] && exit 0; sleep 2; done; exit 1",
            quiet=True,
        )
        remote.run(f"docker rm -f {APP_CONTAINER} >/dev/null 2>&1 || true", quiet=True)
        remote.run(
            f"docker run -d --init --name {APP_CONTAINER} --restart unless-stopped --network {NETWORK} --env-file {REMOTE_DIR}/.env.runtime "
            f"--security-opt no-new-privileges:true -p 127.0.0.1:{HOST_PORT}:8080 "
            f"-v tender_radar_documents:/app/tender_documents {IMAGE}"
        )
        remote.run(
            f"for i in $(seq 1 30); do docker exec {APP_CONTAINER} wget --spider -q http://127.0.0.1:8080/healthz && exit 0; sleep 2; done; docker logs --tail 80 {APP_CONTAINER}; exit 1"
        )

        nginx_path = f"/etc/nginx/sites-available/{DOMAIN}"
        remote.run(f"test -f {nginx_path} || cp {REMOTE_DIR}/{DOMAIN}.conf {nginx_path}", quiet=True)
        configure_nginx(remote)
        remote.run(f"ln -sfn {nginx_path} /etc/nginx/sites-enabled/{DOMAIN}", quiet=True)
        remote.run("nginx -t && systemctl reload nginx")
        if remote.run(f"test -f /etc/letsencrypt/live/{DOMAIN}/fullchain.pem && echo yes || true", quiet=True) != "yes":
            remote.run(f"certbot --nginx --non-interactive --agree-tos --redirect -d {DOMAIN}")
        remote.run("nginx -t && systemctl reload nginx")
        remote.run(f"rm -f {REMOTE_DIR}/{tar_path.name}", quiet=True)

    print(f"Deploy complete: https://{DOMAIN}")


def main():
    parser = argparse.ArgumentParser(description="Deploy Tender Radar to the Airassvet server")
    parser.add_argument("--host", default="185.192.246.92")
    parser.add_argument("--user", default="root")
    parser.add_argument("--ssh-port", type=int, default=22)
    parser.add_argument("--ssh-password", default="")
    parser.add_argument("--reuse-runtime", action="store_true", help="Reuse the deployed runtime image; only rebuild the Go application (Linux amd64)")
    parser.add_argument("--env-file", default=str(ROOT / ".env"))
    args = parser.parse_args()
    try:
        deploy(args)
    except Exception as error:
        print(f"Deploy failed: {error}", file=sys.stderr)
        raise SystemExit(1)


if __name__ == "__main__":
    main()
