import contextlib
import io
import os
import tempfile
import unittest
from unittest import mock

import requests

import download


def fake_response(chunks, error=None):
    response = mock.MagicMock()
    response.__enter__.return_value = response
    response.iter_content.return_value = chunks
    response.raise_for_status.side_effect = error
    return response


class DownloadTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.raw_dir = folder.name

    def test_url_and_path_names(self):
        url = download.parquet_url("green", 3)
        self.assertTrue(url.endswith("/green_tripdata_2025-03.parquet"))
        path = download.raw_path(self.raw_dir, "green", 3)
        self.assertEqual(path.parent.name, "green")

    def test_downloads_through_part_file_and_sets_timeout(self):
        with mock.patch.object(download.requests, "get",
                               return_value=fake_response([b"ab", b"cd"])) as get:
            target = download.fetch_month(self.raw_dir, "yellow", 1)
        self.assertEqual(target.read_bytes(), b"abcd")
        self.assertFalse(os.path.exists(str(target) + ".part"))
        self.assertEqual(get.call_args.kwargs["timeout"], download.TIMEOUT_SECONDS)

    def test_existing_file_is_skipped(self):
        target = download.raw_path(self.raw_dir, "yellow", 2)
        target.parent.mkdir(parents=True)
        target.write_bytes(b"old")
        with mock.patch.object(download.requests, "get") as get:
            download.fetch_month(self.raw_dir, "yellow", 2)
        get.assert_not_called()
        self.assertEqual(target.read_bytes(), b"old")

    def test_failed_download_raises_and_leaves_no_files(self):
        error = requests.HTTPError("404")
        with mock.patch.object(download.requests, "get",
                               return_value=fake_response([b"x"], error)):
            with self.assertRaises(download.DownloadError):
                download.fetch_month(self.raw_dir, "yellow", 4)
        target = download.raw_path(self.raw_dir, "yellow", 4)
        self.assertFalse(target.exists())
        self.assertFalse(os.path.exists(str(target) + ".part"))


def get_by_url(failing_month):
    def fake_get(url, **kwargs):
        if f"-{failing_month:02d}." in url:
            return fake_response([b"x"], requests.HTTPError("503"))
        return fake_response([b"data"])
    return fake_get


class FetchAllTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.raw_dir = folder.name
        self.jobs = [("yellow", 1), ("yellow", 2), ("green", 1), ("green", 2)]

    def test_failed_file_is_reported_after_the_others_finish(self):
        output = io.StringIO()
        with mock.patch.object(download.requests, "get", side_effect=get_by_url(2)):
            with contextlib.redirect_stdout(output), self.assertRaises(SystemExit) as caught:
                download.fetch_all(self.raw_dir, self.jobs, 2)
        message = str(caught.exception)
        self.assertIn("2 download(s) failed", message)
        self.assertIn("yellow_tripdata_2025-02.parquet", message)
        self.assertIn("green_tripdata_2025-02.parquet", message)
        self.assertNotIn("yellow_tripdata_2025-01.parquet", message)
        self.assertTrue(download.raw_path(self.raw_dir, "yellow", 1).exists())
        self.assertTrue(download.raw_path(self.raw_dir, "green", 1).exists())
        self.assertEqual(output.getvalue().count("FAILED"), 2)

    def test_one_progress_line_per_file_and_existing_files_are_skipped(self):
        existing = download.raw_path(self.raw_dir, "yellow", 1)
        existing.parent.mkdir(parents=True)
        existing.write_bytes(b"old")
        output = io.StringIO()
        with mock.patch.object(download.requests, "get",
                               side_effect=get_by_url(99)) as get:
            with contextlib.redirect_stdout(output):
                download.fetch_all(self.raw_dir, self.jobs, 3)
        self.assertEqual(get.call_count, 3)
        self.assertEqual(existing.read_bytes(), b"old")
        lines = output.getvalue().splitlines()
        self.assertEqual(len([line for line in lines if line.startswith("[")]), 3)
        self.assertTrue(all(line.startswith("[") or "already" in line for line in lines))

if __name__ == "__main__":
    unittest.main()
