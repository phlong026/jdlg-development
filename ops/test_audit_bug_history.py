"""Unit coverage for the non-executing historical declaration census."""
import unittest
from audit_bug_history import added_names, test_name as marker


class DeclarationAudit(unittest.TestCase):
    def test_languages_and_noise(self):
        for path, line, expected in [
            ("x_test.go", "func TestPublic(t *testing.T) {", "TestPublic"),
            ("x_test.go", "func TestHelper()", None),
            ("x_test.go", "// func TestPublic(t *testing.T)", None),
            ("test_x.py", "    def test_public(self):", "test_public"),
            ("FooTest.java", " public void guard() throws Exception {", "guard"),
            ("x.test.mjs", "  test('两个入口', async () => {", "两个入口"),
            ("x.test.js", 'it("header", function () {', "header"),
            ("x.test.js", "test(`case ${ext}`, () => {", None),
            ("x.test.js", "test.skip('pending', () => {", None),
            ("test-x.sh", "test -f a", None),
        ]:
            with self.subTest(line=line):
                self.assertEqual(marker(line, path), expected)

    def test_changed_declaration_is_not_a_new_test(self):
        patch = """+++ b/x.test.js
@@ -10 +10,3 @@
-test('same', () => {
+test('same', async () => {
+  test('new', () => {
+  test('new', () => {
 test('context', () => {
"""
        self.assertEqual(added_names(patch, 'x.test.js'), {'new'})

    def test_deleted_only(self):
        self.assertEqual(added_names('-func TestX(t *testing.T) {', 'x_test.go'), set())


if __name__ == "__main__":
    unittest.main()
