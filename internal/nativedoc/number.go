package nativedoc

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var builtInFormats = map[int]string{
	1: "0", 2: "0.00", 3: "#,##0", 4: "#,##0.00",
	5: "$#,##0;($#,##0)", 6: "$#,##0;[Red]($#,##0)",
	7: "$#,##0.00;($#,##0.00)", 8: "$#,##0.00;[Red]($#,##0.00)",
	9: "0%", 10: "0.00%", 11: "0.00E+00",
	14: "m/d/yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy", 18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yy h:mm",
	37: "#,##0;(#,##0)", 38: "#,##0;[Red](#,##0)", 39: "#,##0.00;(#,##0.00)", 40: "#,##0.00;[Red](#,##0.00)",
	45: "mm:ss",
}

var dateLayouts = map[string]string{
	"m/d/yy": "1/2/06", "mm/dd/yy": "01/02/06", "mm/dd/yyyy": "01/02/2006", "m/d/yyyy": "1/2/2006",
	"dd/mm/yy": "02/01/06", "dd/mm/yyyy": "02/01/2006", "d/m/yyyy": "2/1/2006",
	"dd-mm-yyyy": "02-01-2006", "dd-mm-yy": "02-01-06", "yyyy-mm-dd": "2006-01-02", "yyyy/mm/dd": "2006/01/02",
	"d-mmm-yy": "2-Jan-06", "d-mmm": "2-Jan", "mmm-yy": "Jan-06", "mmm yyyy": "Jan 2006", "mmmm yyyy": "January 2006",
	"h:mm am/pm": "3:04 PM", "h:mm:ss am/pm": "3:04:05 PM", "h:mm": "15:04", "hh:mm": "15:04", "h:mm:ss": "15:04:05", "hh:mm:ss": "15:04:05", "mm:ss": "04:05",
	"m/d/yy h:mm": "1/2/06 15:04", "yyyy-mm-dd hh:mm": "2006-01-02 15:04", "yyyy-mm-dd hh:mm:ss": "2006-01-02 15:04:05",
}

func (wb *workbook) date(x float64, layout string) (string, error) {
	if x < 0 || x > 2958466 {
		return "", fmt.Errorf("unsupported spreadsheet date")
	}
	base := time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	if wb.date1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else if int(x) == 60 {
		return "", fmt.Errorf("invalid Excel leap day")
	} else if x >= 61 {
		x--
	}
	date := base.AddDate(0, 0, int(x)).Add(time.Duration(math.Round((x-math.Floor(x))*86400)) * time.Second)
	if date.Year() > 9999 {
		return "", fmt.Errorf("unsupported spreadsheet date")
	}
	return date.Format(layout), nil
}

// Accept only complete patterns. Guessing a partial format can silently
// change units, sign, currency, or scale.
var decimalPattern = regexp.MustCompile(`^(\(?)("[^"]*"|[$€£¥]?)( *)(#,##0|0{1,32})(?:\.(0{0,15}#{0,15}))?(%?)( *"[^"]*")?(\)?)$`)

func (wb *workbook) number(s *style, id int, raw string, x float64) (string, error) {
	if id == 0 || id == 49 {
		return raw, nil
	}
	code, ok := wb.formats[id]
	if !ok {
		code = builtInFormats[id]
	}
	if len(code) > 256 || code == "" {
		return "", fmt.Errorf("unsupported spreadsheet number format %d", id)
	}
	if strings.EqualFold(code, "General") {
		return raw, nil
	}
	if layout := dateLayouts[strings.ToLower(code)]; layout != "" {
		v, err := wb.date(x, layout)
		if strings.HasPrefix(code, "h:") {
			v = strings.TrimPrefix(v, "0")
		}
		return v, err
	}
	if code == "0.00E+00" {
		return strconv.FormatFloat(x, 'E', 2, 64), nil
	}
	sections := strings.Split(code, ";")
	if len(sections) > 4 {
		return "", fmt.Errorf("invalid spreadsheet format %d", id)
	}
	sign := ""
	pattern := sections[0]
	if x < 0 {
		if len(sections) > 1 {
			pattern = sections[1]
		} else {
			sign = "-"
		}
	} else if x == 0 && len(sections) > 2 {
		pattern = sections[2]
	}
	if strings.HasPrefix(pattern, "[Red]") {
		s.ink = rgb("FF0000", s.ink)
		pattern = strings.TrimPrefix(pattern, "[Red]")
	}
	m := decimalPattern.FindStringSubmatch(pattern)
	if m == nil || (m[1] == "") != (m[8] == "") || strings.HasSuffix(pattern, ".") {
		return "", fmt.Errorf("unsupported spreadsheet number format %d", id)
	}
	// A binary float formatted directly with 'f' can round decimal halves
	// down (e.g. 2.675). Use its bounded shortest decimal form for display
	// rounding, and apply percent scaling before rounding to fixed places.
	value, ok := new(big.Rat).SetString(strconv.FormatFloat(math.Abs(x), 'g', -1, 64))
	if !ok {
		return "", fmt.Errorf("invalid numeric cell")
	}
	if m[6] != "" {
		value.Mul(value, big.NewRat(100, 1))
	}
	whole, fraction, _ := strings.Cut(value.FloatString(len(m[5])), ".")
	if m[4] == "#,##0" {
		var b strings.Builder
		for i := range len(whole) {
			if i > 0 && (len(whole)-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteByte(whole[i])
		}
		whole = b.String()
	} else if len(whole) < len(m[4]) {
		whole = strings.Repeat("0", len(m[4])-len(whole)) + whole
	}
	for len(fraction) > 0 && m[5][len(fraction)-1] == '#' && fraction[len(fraction)-1] == '0' {
		fraction = fraction[:len(fraction)-1]
	}
	if fraction != "" {
		whole += "." + fraction
	}
	return sign + m[1] + strings.Trim(m[2], `"`) + m[3] + whole + m[6] + strings.ReplaceAll(m[7], `"`, "") + m[8], nil
}
