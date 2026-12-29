"""Local DWARF wide-field plate solving. Stdin contains 16 centered 960² frames."""
import json
import math
import sys

import numpy as np
from PIL import Image
from astropy import units as u
from astropy.coordinates import AltAz, EarthLocation, SkyCoord
from astropy.time import Time
from astropy.utils import iers
import tetra3

# ESA tetra3 0.1 uses this alias for factorial. NumPy 2 removed it.
if not hasattr(np, "math"):
    np.math = math
iers.conf.auto_download = False


def solve(image, timestamp, latitude, longitude, height, x=480., y=480.):
    solver = tetra3.Tetra3()
    # The central half of the 1920-wide rectilinear stream spans roughly 24°.
    match = solver.solve_from_image(
        image, target_pixel=(y, x), fov_estimate=24, fov_max_error=4, distortion=[-.04, .04],
        match_radius=.003, match_threshold=1e-6, pattern_checking_stars=10,
        solve_timeout=6000, sigma=4, min_area=3, max_area=120,
        max_axis_ratio=2.5, max_returned=60, binary_open=False)
    if (match["RA"] is None or match["Matches"] < 8 or
            not 0 <= match["RMSE"] < 90 or not 0 <= match["Prob"] <= 1e-6):
        return None
    site = EarthLocation.from_geodetic(longitude * u.deg, latitude * u.deg, height * u.m)
    sky = SkyCoord(ra=match["RA_target"] * u.deg, dec=match["Dec_target"] * u.deg, frame="icrs")
    horizontal = sky.transform_to(AltAz(obstime=Time(timestamp, format="unix"), location=site))
    return dict(Azimuth=float(horizontal.az.deg), Elevation=float(horizontal.alt.deg),
                Matches=int(match["Matches"]), ResidualArcsec=float(match["RMSE"]))


if __name__ == "__main__":
    frames = np.frombuffer(sys.stdin.buffer.read(), np.uint8).reshape((16, 960, 960))
    # Preserve faint stars by averaging in floating point before centroiding.
    frame = Image.fromarray(frames.mean(axis=0, dtype=np.float32))
    print(json.dumps(solve(frame, *map(float, sys.argv[1:])), allow_nan=False))
