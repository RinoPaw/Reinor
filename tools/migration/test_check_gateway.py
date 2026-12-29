import unittest

from check_gateway import SETTINGS, check


class GatewayNames(unittest.TestCase):
    def test_migration(self):
        old = " ".join(f'"RINOMESH_{name}=value with spaces"' for name in SETTINGS)
        origin = " REINOR_MCP_ORIGIN=https://issuer.example.org"
        new = old.replace("RINOMESH_", "REINOR_")
        code, lines = check(old + origin, False)
        self.assertEqual((code, len(lines)), (1, 4))
        self.assertNotIn("value with spaces", str(lines))
        self.assertEqual(check(new + origin, False)[0], 0)
        self.assertEqual(check(new + origin + " " + old, False)[0], 1)
        self.assertEqual(check(old + origin, True)[0], 1)
        self.assertEqual(check(new, False)[0], 1)
        self.assertEqual(check("", True)[0], 2)
        self.assertEqual(check("REINOR_JOIN_DB=", False)[0], 1)
        self.assertEqual(check(new.replace('"REINOR_LISTEN_ADDR=value with spaces"', '') + origin, False)[0], 0)
