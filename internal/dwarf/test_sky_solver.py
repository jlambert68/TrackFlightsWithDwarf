"""Run with the optional sky virtual environment. Uses only local catalog data."""
import math
import unittest
import numpy as np
from PIL import Image
from scipy.ndimage import gaussian_filter
import tetra3

from sky_solver import solve


class SolverTest(unittest.TestCase):
    def test_projected_sky(self):
        # Optical axis at RA 0, Dec 0. Render a 24-degree pinhole projection.
        field = np.zeros((960, 960), dtype=np.float32)
        scale = 480 / math.tan(math.radians(12))
        for _, _, x, y, z, mag in tetra3.Tetra3().star_table:
            if x < .94:
                continue
            row, col = int(480 - z / x * scale), int(480 - y / x * scale)
            if 0 < row < 960 and 0 < col < 960:
                field[row, col] += 3000 * 10 ** (-.2 * mag)
        solution = solve(Image.fromarray(gaussian_filter(field, 1)), 1798481407, 59, 18, 30)
        self.assertIsNotNone(solution)
        self.assertAlmostEqual(solution["Azimuth"], 211.22, delta=.06)
        self.assertAlmostEqual(solution["Elevation"], 27.35, delta=.06)
        self.assertGreaterEqual(solution["Matches"], 8)

    def test_blank_field(self):
        self.assertIsNone(solve(Image.new("L", (960, 960)), 1798481407, 59, 18, 30))


if __name__ == "__main__":
    unittest.main()
