import tempfile
import unittest
from pathlib import Path

from check_docs import check_document


class DocumentChecks(unittest.TestCase):
    def check(self, text, files=()):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in files:
                target = root / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text('example', encoding='utf-8')
            document = root / 'README.md'
            document.write_text(text, encoding='utf-8')
            return check_document(document)

    def test_missing_link_reports_line(self):
        errors = self.check('# Title\n\n[bad](missing.md)\n')
        self.assertEqual(len(errors), 1)
        self.assertIn(':3:', errors[0])
        self.assertIn('missing.md', errors[0])

    def test_chinese_encoded_and_parenthesized_paths(self):
        self.assertEqual(self.check(
            '[a](说明.md) [b](my%20file.md#section) [c](food(1).md)\n',
            ['说明.md', 'my file.md', 'food(1).md']), [])

    def test_external_anchor_and_code_examples_are_ignored(self):
        self.assertEqual(self.check(
            '[web](https://example.com) [mail](mailto:a@example.com) [here](#title)\n'
            '`[inline](missing.md)`\n```markdown\n[code](missing.md)\n```\n'), [])

    def test_bad_json_reports_error(self):
        errors = self.check('```json\n{"x":}\n```\n')
        self.assertEqual(len(errors), 1)
        self.assertIn('JSON', errors[0])

    def test_valid_json_and_tilde_fence(self):
        self.assertEqual(self.check('~~~json\n{"x": null}\n~~~\n'), [])

    def test_unclosed_json_fence_fails(self):
        self.assertTrue(self.check('```json\n{}\n'))


if __name__ == '__main__':
    unittest.main()
