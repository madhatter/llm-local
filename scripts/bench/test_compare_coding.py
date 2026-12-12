import unittest

from compare_coding import count_results, extract_files


class ExtractFilesTest(unittest.TestCase):
    def test_single_file(self) -> None:
        response = "=== FILE: main_test.go\n```go\npackage main\n```\n"
        self.assertEqual(extract_files(response), {"main_test.go": "package main\n"})

    def test_multiple_files_keep_order_and_content(self) -> None:
        response = (
            "=== FILE: a.go\n```go\npackage main\n\nfunc a() {}\n```\n"
            "some prose in between\n"
            "=== FILE: b_test.go\n```go\npackage main\n```\n"
        )
        files = extract_files(response)
        self.assertEqual(list(files), ["a.go", "b_test.go"])
        self.assertEqual(files["a.go"], "package main\n\nfunc a() {}\n")

    def test_decorated_header_and_path_are_normalized(self) -> None:
        response = "=== FILE: `scripts/x_test.go`\n```go\npackage main\n```\n"
        self.assertEqual(list(extract_files(response)), ["x_test.go"])

    def test_block_without_header_is_ignored(self) -> None:
        response = "```go\npackage main\n```\n"
        self.assertEqual(extract_files(response), {})

    def test_only_first_block_after_header_counts(self) -> None:
        response = (
            "=== FILE: a.go\n```go\npackage main\n```\n"
            "Usage:\n```go\nfmt.Println()\n```\n"
        )
        self.assertEqual(extract_files(response), {"a.go": "package main\n"})

    def test_unterminated_block_is_dropped(self) -> None:
        response = "=== FILE: a.go\n```go\npackage main\n"
        self.assertEqual(extract_files(response), {})

    def test_non_go_fence_after_header_is_skipped(self) -> None:
        response = "=== FILE: a.go\n```text\nnote\n```\n```go\npackage main\n```\n"
        self.assertEqual(extract_files(response), {"a.go": "package main\n"})


class CountResultsTest(unittest.TestCase):
    def test_counts_tests_and_subtests(self) -> None:
        output = (
            "=== RUN   TestA\n--- PASS: TestA (0.00s)\n"
            "=== RUN   TestB\n    --- PASS: TestB/one (0.00s)\n    --- FAIL: TestB/two (0.00s)\n"
            "--- FAIL: TestB (0.00s)\nFAIL\n"
        )
        self.assertEqual(count_results(output), (2, 2))

    def test_build_failure_has_no_results(self) -> None:
        self.assertEqual(count_results("# llm_orchestrator\n./x.go:1: syntax error\nFAIL\n"), (0, 0))


if __name__ == "__main__":
    unittest.main()
