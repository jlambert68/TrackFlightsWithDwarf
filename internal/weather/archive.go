package weather

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
)

func (c *Client) archive(ctx context.Context, grid *Grid) error {
	info, err := exec.LookPath("gdalinfo")
	if err != nil {
		return ErrDecoder
	}
	locate, err := exec.LookPath("gdallocationinfo")
	if err != nil {
		return ErrDecoder
	}
	select {
	case c.archiveSlots <- struct{}{}:
		defer func() { <-c.archiveSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}

	address := fmt.Sprintf("%s/%s/MESAN_%s+000H00M", c.archiveURL, grid.ValidAt.Format("200601"), grid.ValidAt.Format("200601021500"))
	file, err := c.downloadArchive(ctx, address)
	if err != nil {
		return err
	}
	defer os.Remove(file)
	return sampleArchive(ctx, info, locate, file, grid)
}

func (c *Client) downloadArchive(ctx context.Context, address string) (string, error) {
	res, err := c.get(ctx, address)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	file, err := os.CreateTemp("", "trackflights-mesan-*.grib")
	if err != nil {
		return "", err
	}
	const maxSize = 160 << 20
	size, copyErr := io.Copy(file, io.LimitReader(res.Body, maxSize+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || size > maxSize {
		os.Remove(file.Name())
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return "", fmt.Errorf("SMHI archive exceeds %d MiB", maxSize>>20)
	}
	return file.Name(), nil
}

func sampleArchive(ctx context.Context, info, locate, file string, grid *Grid) error {
	metadata, err := exec.CommandContext(ctx, info, "-json", file).Output()
	if err != nil {
		return fmt.Errorf("read MESAN grid bands: %w", err)
	}
	var dataset struct {
		Bands []struct {
			Number   int                          `json:"band"`
			Metadata map[string]map[string]string `json:"metadata"`
		} `json:"bands"`
	}
	if err := json.Unmarshal(metadata, &dataset); err != nil {
		return err
	}
	fields := map[string]string{
		"TMP": "2-HTGL", "UGRD": "10-HTGL", "VGRD": "10-HTGL", "CDCB": "0-SFC",
		"TCDC": "0-SFC", "CDCT": "0-SFC", "VIS": "0-HTGL",
	}
	elements := make(map[int]string)
	args := []string{"-xml", "-wgs84"}
	for _, band := range dataset.Bands {
		meta := band.Metadata[""]
		element := meta["GRIB_ELEMENT"]
		level, wanted := fields[element]
		if !wanted || meta["GRIB_SHORT_NAME"] != level || meta["GRIB_VALID_TIME"] != strconv.FormatInt(grid.ValidAt.Unix(), 10) {
			continue
		}
		elements[band.Number] = element
		args = append(args, "-b", strconv.Itoa(band.Number))
		delete(fields, element)
	}
	if len(elements) == 0 {
		return ErrNoData
	}
	cmd := exec.CommandContext(ctx, locate, append(args, file)...)
	var coordinates bytes.Buffer
	for _, cell := range grid.Cells {
		fmt.Fprintf(&coordinates, "%.6f %.6f\n", cell.Longitude, cell.Latitude)
	}
	cmd.Stdin = &coordinates
	output, err := cmd.Output()
	if err != nil {
		// GDAL exits with status 1 when one or more requested points are outside the grid.
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(output) == 0 {
			return fmt.Errorf("sample MESAN grid: %w", err)
		}
	}

	var reports struct {
		Cells []struct {
			Bands []struct {
				Number int    `xml:"band,attr"`
				Value  string `xml:"Value"`
			} `xml:"BandReport"`
		} `xml:"Report"`
	}
	wrapped := append(append([]byte("<Grid>"), output...), []byte("</Grid>")...)
	if err := xml.Unmarshal(wrapped, &reports); err != nil {
		return err
	}
	if len(reports.Cells) != len(grid.Cells) {
		return fmt.Errorf("MESAN returned %d of %d requested grid points", len(reports.Cells), len(grid.Cells))
	}
	found := false
	for index, report := range reports.Cells {
		data := make(map[string]float64, len(report.Bands))
		for _, band := range report.Bands {
			if n, err := strconv.ParseFloat(band.Value, 64); err == nil {
				data[elements[band.Number]] = n
			}
		}
		conditions := &Conditions{
			TemperatureC: value(data, "TMP", -100, 70), // GDAL converts GRIB temperatures to Celsius.
			CloudCover:   value(data, "TCDC", 0, 1),    // MESAN's archived field stores a fraction.
			CloudBaseM:   value(data, "CDCB", 0, 20000),
			CloudTopM:    value(data, "CDCT", 0, 24000),
			VisibilityKM: value(data, "VIS", 0, 1000000),
		}
		if conditions.VisibilityKM != nil {
			*conditions.VisibilityKM /= 1000
		}
		if u, v := value(data, "UGRD", -125, 125), value(data, "VGRD", -125, 125); u != nil && v != nil {
			speed := math.Hypot(*u, *v)
			conditions.WindMPS = &speed
		}
		if conditions.TemperatureC != nil || conditions.CloudCover != nil || conditions.CloudBaseM != nil || conditions.WindMPS != nil || conditions.VisibilityKM != nil {
			grid.Cells[index].Conditions = conditions
			found = true
		}
	}
	if !found {
		return ErrNoData
	}
	return nil
}
