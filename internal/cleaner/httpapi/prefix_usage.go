package httpapi

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

var counterSegment = regexp.MustCompile(`^(.+)_([0-9]{1,18})_?$`)

type sequenceRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type prefixUsage struct {
	Used    []sequenceRange `json:"used"`
	Missing []sequenceRange `json:"missing"`
	Highest int64           `json:"highest"`
}

func analyzeSequences(values []int64, ceiling int64) prefixUsage {
	result := prefixUsage{Used: []sequenceRange{}, Missing: []sequenceRange{}}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	for _, seq := range values {
		if seq < 1 || seq <= result.Highest {
			continue
		}
		if seq-result.Highest > 1 {
			result.Missing = append(result.Missing, sequenceRange{result.Highest + 1, seq - 1})
		}
		if len(result.Used) > 0 && seq-result.Highest == 1 {
			result.Used[len(result.Used)-1].End = seq
		} else {
			result.Used = append(result.Used, sequenceRange{seq, seq})
		}
		result.Highest = seq
	}
	if ceiling > result.Highest {
		result.Missing = append(result.Missing, sequenceRange{result.Highest + 1, ceiling})
	}
	return result
}

type materialUsage struct {
	Material string `json:"material"`
	Count    int64  `json:"count"`
}

func readPrefixUsage(ctx context.Context, conn *pgx.Conn, prefix, tenant string, counters []prefixSeqRow) ([]materialUsage, error) {
	rows, err := conn.Query(ctx, `SELECT serial_no, COALESCE(btrim(material_code),'')
		FROM smom.mes_serial_no WHERE tenant_id::text=$2 AND starts_with(serial_no,$1)`, prefix, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type format struct {
		base   string
		width  int
		values []int64
	}
	formats := make(map[int]format)
	for index, counter := range counters {
		if match := counterSegment.FindStringSubmatch(counter.Segment); match != nil {
			formats[index] = format{base: match[1], width: len(match[2])}
		}
	}
	counts := map[string]map[string]struct{}{}
	for rows.Next() {
		var serial, material string
		if err := rows.Scan(&serial, &material); err != nil {
			return nil, err
		}
		if counts[material] == nil {
			counts[material] = map[string]struct{}{}
		}
		counts[material][serial] = struct{}{}
		for i, f := range formats {
			tail, matched := strings.CutPrefix(serial, f.base)
			if !matched || len(tail) != f.width || strings.Trim(tail, "0123456789") != "" {
				continue
			}
			seq, _ := strconv.ParseInt(tail, 10, 64)
			f.values = append(f.values, seq)
			formats[i] = f
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, f := range formats {
		usage := analyzeSequences(f.values, counters[i].Current)
		counters[i].Usage = &usage
	}
	materials := make([]materialUsage, 0, len(counts))
	for material, serials := range counts {
		materials = append(materials, materialUsage{material, int64(len(serials))})
	}
	sort.Slice(materials, func(i, j int) bool { return materials[i].Material < materials[j].Material })
	return materials, nil
}
