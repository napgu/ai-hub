"""PostgreSQL preflight and encrypted backups for the host version manager."""

from contextlib import contextmanager
from datetime import datetime, timezone
import fcntl
import hashlib
from itertools import islice
import json
import os
from pathlib import Path
import re
import stat

from common import ROOT, BACKUP_RE, Failure, run

BACKUP_PAGE_SIZE = 30


@contextmanager
def _backup_directory():
    # Pin the same directory for validation, locking and deletion.
    try:
        directory = os.open(ROOT / "backups", os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    except OSError:
        raise Failure("无法打开备份目录") from None
    try:
        yield directory
    finally:
        os.close(directory)


def _open_file(directory, name):
    fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)
    return os.fdopen(fd, "rb")


def _artifact(directory, name, verify=False):
    if not isinstance(name, str) or not BACKUP_RE.fullmatch(name):
        raise Failure("备份文件名无效")
    checksum = name + ".sha256"
    try:
        stamp = datetime.strptime(name, "gateway-%Y%m%dT%H%M%SZ.dump.age")
        info = os.stat(name, dir_fd=directory, follow_symlinks=False)
        manifest = os.stat(checksum, dir_fd=directory, follow_symlinks=False)
        if not stat.S_ISREG(info.st_mode) or not stat.S_ISREG(manifest.st_mode) or not info.st_size:
            raise Failure("备份或校验文件无效")
        # The drill script runs sha256sum -c. Only allow this exact file as its input.
        with _open_file(directory, checksum) as stream:
            line = stream.read(256)
        digest = line[:64]
        if not re.fullmatch(b"[0-9a-f]{64}", digest) or line[64:] != b"  " + name.encode() + b"\n":
            raise Failure("备份校验文件格式无效")
        if verify:
            actual = hashlib.sha256()
            with _open_file(directory, name) as stream:
                for block in iter(lambda: stream.read(1024 * 1024), b""):
                    actual.update(block)
            if actual.hexdigest().encode() != digest:
                raise Failure("备份 SHA-256 校验失败")
            # Hashing can take a while. Refuse to rely on files that have
            # disappeared, been replaced or changed outside the backup lock.
            for filename, before in ((name, info), (checksum, manifest)):
                after = os.stat(filename, dir_fd=directory, follow_symlinks=False)
                if not os.path.samestat(before, after) or before.st_ctime_ns != after.st_ctime_ns:
                    raise Failure("校验期间备份发生变化，请重试")
    except (OSError, ValueError):
        raise Failure("无法读取备份或校验文件") from None
    return {"name": name, "size": info.st_size, "created_at": stamp.replace(tzinfo=timezone.utc).isoformat()}


def _artifacts(directory):
    try:
        names = sorted((name for name in os.listdir(directory) if BACKUP_RE.fullmatch(name)), reverse=True)
    except OSError:
        raise Failure("无法列出备份目录") from None
    for name in names:
        try:
            yield _artifact(directory, name)
        except Failure:
            continue  # Incomplete pairs, invalid files or concurrent pruning.


def backups(offset=0, limit=BACKUP_PAGE_SIZE):
    try:
        with _backup_directory() as directory:
            return list(islice(_artifacts(directory), offset, offset + limit))
    except Failure:
        return []  # No backup directory yet, or inaccessible.


@contextmanager
def _backup_lock(directory):
    # Share scripts/backup-postgres.sh's lock, including for scheduled backups.
    try:
        fd = os.open(".backup.lock", os.O_WRONLY | os.O_CREAT | os.O_NOFOLLOW | os.O_NONBLOCK,
                     0o600, dir_fd=directory)
    except OSError:
        raise Failure("无法打开备份锁") from None
    with os.fdopen(fd, "w") as lock:
        if not stat.S_ISREG(os.fstat(lock.fileno()).st_mode):
            raise Failure("备份锁无效")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError:
            raise Failure("无法获取备份锁，请在其他备份任务结束后重试") from None
        yield


def delete_backup(name, log):
    with _backup_directory() as directory, _backup_lock(directory):
        # Re-evaluate the newest complete pair at execution time. The dashboard
        # may be stale, and a newer file alone is no guarantee of a usable copy.
        _artifact(directory, name)
        latest = next(_artifacts(directory), None)
        if not latest or name >= latest["name"]:
            raise Failure("必须保留最近一次完整备份，无法删除")
        log(f"正在校验将保留的最新备份 {latest['name']}")
        _artifact(directory, latest["name"], verify=True)
        _artifact(directory, name)
        try:
            os.unlink(name, dir_fd=directory)
        except OSError:
            raise Failure("删除旧备份失败") from None
        try:
            os.unlink(name + ".sha256", dir_fd=directory)
        except OSError:
            raise Failure("旧备份已删除，校验文件清理失败，请在宿主机检查") from None
        log(f"已删除旧备份 {name} 及其校验文件")


def backup(log):
    log("正在加密备份 PostgreSQL 数据库")
    output = run(str(ROOT / "scripts/backup-postgres.sh"), timeout=3600, error="数据库加密备份失败")
    prefix = f"encrypted PostgreSQL backup written to {ROOT / 'backups'}/"
    names = [line[len(prefix):] for line in output.splitlines() if line.startswith(prefix)]
    if len(names) != 1:
        raise Failure("无法确认新备份文件")
    name = names[0]
    with _backup_directory() as directory:
        _artifact(directory, name, verify=True)
    log(f"备份已通过 SHA-256 校验，文件为 {name}")
    return name


def drill(name, log):
    # The script rechecks the digest before decrypting into a disposable volume.
    with _backup_directory() as directory:
        _artifact(directory, name)
    log(f"正在隔离环境中演练恢复 {name}")
    run(str(ROOT / "scripts/restore-drill.sh"), str(ROOT / "backups" / name),
        timeout=7200, error="数据库恢复演练失败，请检查备份、密钥及临时卷清理状态")
    log("数据库恢复演练通过")


def _target_migrations(target):
    # Mirror internal/store/migrate.go: full filenames (two migrations share 0058),
    # lexical order and SHA-256 of the original bytes, including line endings.
    directory = target
    migrations = []
    try:
        for part in ("internal", "store", "migrations"):
            directory = directory / part
            if not stat.S_ISDIR(directory.lstat().st_mode):
                raise Failure("目标版本的迁移目录无效")
        for path in sorted(directory.iterdir()):
            if not path.name.endswith(".sql"):
                continue
            if not stat.S_ISREG(path.lstat().st_mode):
                raise Failure("目标版本的迁移文件无效")
            sql = path.read_bytes()
            if not sql.strip():
                raise Failure("目标版本包含空迁移文件")
            migrations.append([path.name, hashlib.sha256(sql).hexdigest()])
    except OSError:
        raise Failure("无法读取目标版本的数据库迁移文件") from None
    if not migrations:
        raise Failure("目标版本缺少数据库迁移文件")
    return migrations


def check(target: Path, allow_pending: bool) -> int:
    expected = _target_migrations(target)
    # Read the SCRAM password inside PostgreSQL's container only.
    output = run(
        str(ROOT / "scripts/compose.sh"), "exec", "-T", "postgres", "sh", "-eu", "-c",
        '''PGPASSWORD=$(cat /run/secrets/postgres_password)
           export PGPASSWORD
           exec psql --host=127.0.0.1 --username=gateway --dbname=gateway --no-password \
             --no-psqlrc --tuples-only --no-align --set=ON_ERROR_STOP=1 --command="$1"''',
        "check-migrations",
        """SELECT json_agg(json_build_array(name, encode(checksum, 'hex')) ORDER BY name COLLATE "C")
           FROM schema_migrations""",
        error="无法读取 PostgreSQL 迁移记录",
    )
    try:
        applied = json.loads(output)
    except ValueError:
        raise Failure("无法解析数据库迁移记录") from None
    if not isinstance(applied, list) or not applied:
        raise Failure("数据库迁移记录为空或无效")
    # Reject downgrades, gaps, unknown migrations and modified SQL before deployment.
    if applied != expected[:len(applied)]:
        raise Failure("数据库迁移记录与目标版本不兼容，已阻止切换")
    pending = len(expected) - len(applied)
    if pending and not allow_pending:
        raise Failure(f"目标版本仍有 {pending} 项数据库迁移未执行")
    return pending
