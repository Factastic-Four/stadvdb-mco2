import sys
from concurrent.futures import ThreadPoolExecutor, as_completed
from pathlib import Path

import requests

BASE_URL = "https://d37ci6vzurychx.cloudfront.net/trip-data"
TIMEOUT_SECONDS = 120
CHUNK_BYTES = 1 << 20
YEAR = 2025


class DownloadError(Exception):
    pass


def parquet_name(color, month):
    return f"{color}_tripdata_{YEAR}-{month:02d}.parquet"


def parquet_url(color, month):
    return f"{BASE_URL}/{parquet_name(color, month)}"


def raw_path(raw_dir, color, month):
    return Path(raw_dir) / color / parquet_name(color, month)


def write_chunks(response, part_path):
    with open(part_path, "wb") as handle:
        for chunk in response.iter_content(chunk_size=CHUNK_BYTES):
            handle.write(chunk)


def save_url(url, target):
    part_path = target.with_name(target.name + ".part")
    try:
        with requests.get(url, stream=True, timeout=TIMEOUT_SECONDS) as response:
            response.raise_for_status()
            write_chunks(response, part_path)
    except requests.RequestException as error:
        part_path.unlink(missing_ok=True)
        raise DownloadError(f"{url}: {error}") from error
    part_path.replace(target)


def fetch_month(raw_dir, color, month):
    target = raw_path(raw_dir, color, month)
    if target.exists():
        return target
    target.parent.mkdir(parents=True, exist_ok=True)
    save_url(parquet_url(color, month), target)
    return target


def finish_job(future, job, position, total):
    color, month = job
    name = parquet_name(color, month)
    try:
        future.result()
    except DownloadError as error:
        print(f"[{position}/{total}] FAILED {name}", flush=True)
        return str(error)
    print(f"[{position}/{total}] downloaded {name}", flush=True)
    return None


def download_missing(raw_dir, jobs, workers):
    failures = []
    with ThreadPoolExecutor(max_workers=workers) as pool:
        futures = {pool.submit(fetch_month, raw_dir, *job): job for job in jobs}
        for position, future in enumerate(as_completed(futures), start=1):
            message = finish_job(future, futures[future], position, len(jobs))
            if message:
                failures.append(message)
    return failures


def fetch_all(raw_dir, jobs, workers):
    missing = [job for job in jobs if not raw_path(raw_dir, *job).exists()]
    print(f"{len(jobs) - len(missing)} files already downloaded, {len(missing)} to download")
    failures = download_missing(raw_dir, missing, workers)
    if failures:
        lines = "\n".join(f"  {message}" for message in sorted(failures))
        sys.exit(f"error: {len(failures)} download(s) failed, nothing was cleaned:\n{lines}")
