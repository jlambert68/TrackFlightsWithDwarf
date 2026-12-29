package flight

import (
	"math"
	"time"

	"github.com/jlambert/trackflights/internal/flight/adsb"
)

// Prediction is the camera's aim point. Never feed projected coordinates
// back into CPR, the map's measured trail, or the alignment solver.
type Prediction struct {
	Latitude, Longitude, Height   float64
	TrackDeg, SpeedKnots, Seconds float64
	Source                        string
}

const knotsToMPS = .514444

type groundMotion struct {
	east, north float64
	source      string
}

func estimateMotion(m adsb.Message, trail []TrackPoint, now time.Time, maxAge, window float64) groundMotion {
	velocityAge := now.Sub(m.VelocityTime).Seconds()
	var reported groundMotion
	if m.SpeedKnots != nil && m.HeadingDeg != nil && velocityAge >= 0 && velocityAge <= window &&
		*m.SpeedKnots >= 0 && *m.SpeedKnots <= 1500 && *m.HeadingDeg >= 0 && *m.HeadingDeg < 360 {
		sin, cos := math.Sincos(*m.HeadingDeg * rad)
		v := *m.SpeedKnots * knotsToMPS
		reported = groundMotion{v * sin, v * cos, "ADS-B"}
		if velocityAge <= maxAge {
			return reported
		}
	}
	// The trail contains distinct decoded fixes, never repeated values from
	// callsign/velocity messages. Skip very short intervals dominated by CPR
	// quantization and use the latest suitable baseline for this aircraft.
	origin := Site{Latitude: *m.Latitude, Longitude: *m.Longitude}
	for i := len(trail) - 1; i >= 0; i-- {
		p := trail[i]
		dt := m.PositionTime.Sub(p.Timestamp).Seconds()
		if dt < 1 {
			continue
		}
		if dt > 10 {
			break
		}
		e, n, _ := origin.relative(p.Latitude, p.Longitude, 0)
		speed := math.Hypot(e, n) / dt
		if speed >= 5 && speed <= 1500*knotsToMPS {
			return groundMotion{-e / dt, -n / dt, "Position history"}
		}
		return groundMotion{}
	}
	// A recently reported vector can bridge a gap only when it was valid
	// at the last fix or was received after it. Never renew a fix's age.
	if m.PositionTime.Sub(m.VelocityTime).Seconds() <= maxAge {
		return reported
	}
	return groundMotion{}
}

// Short-distance WGS84 displacement in the aircraft's local tangent frame.
// The midpoint latitude accounts for scale changes on an oblique track.
func (v groundMotion) advance(lat, lon, height, seconds float64) (float64, float64) {
	const eccentricitySquared = 6.69437999014e-3
	sin := math.Sin(lat * rad)
	w := math.Sqrt(1 - eccentricitySquared*sin*sin)
	meridian := 6378137 * (1 - eccentricitySquared) / (w * w * w)
	dlat := v.north * seconds / (meridian + height)
	mid := lat*rad + dlat/2
	sin = math.Sin(mid)
	prime := 6378137 / math.Sqrt(1-eccentricitySquared*sin*sin)
	dlon := v.east * seconds / ((prime + height) * math.Cos(mid))
	return lat + dlat/rad, math.Remainder(lon+dlon/rad, 360)
}
