package usage

import (
	"database/sql"
	"fmt"
	"strings"

	log "github.com/sirupsen/logrus"
)

// FacetTotal is what the requests behind one filter value come to, under the
// other filters of the query.
type FacetTotal struct {
	Requests int64   `json:"requests"`
	Cost     float64 `json:"cost"`
}

func (t FacetTotal) plus(other FacetTotal) FacetTotal {
	return FacetTotal{Requests: t.Requests + other.Requests, Cost: t.Cost + other.Cost}
}

// Add folds another value's requests into this one, for facets that show
// several stored values as one option.
func (t *FacetTotal) Add(other FacetTotal) { *t = t.plus(other) }

// FacetTotals ranks the values of the facets that can grow long, keyed by the
// value the matching query parameter takes.
type FacetTotals struct {
	APIKeyIDs   map[string]FacetTotal `json:"api_key_ids"`
	Models      map[string]FacetTotal `json:"models"`
	Channels    map[string]FacetTotal `json:"channels"`
	ClientNames map[string]FacetTotal `json:"client_names"`
}

func newFacetTotals() FacetTotals {
	return FacetTotals{
		APIKeyIDs:   make(map[string]FacetTotal),
		Models:      make(map[string]FacetTotal),
		Channels:    make(map[string]FacetTotal),
		ClientNames: make(map[string]FacetTotal),
	}
}

func facetRequestCounts(totals map[string]FacetTotal) map[string]int64 {
	counts := make(map[string]int64, len(totals))
	for value, total := range totals {
		counts[value] = total.Requests
	}
	return counts
}

func queryModelFacet(db *sql.DB, params LogQueryParams) ([]string, map[string]FacetTotal, error) {
	where, args := buildWhereClause(params)
	rows, err := db.Query("SELECT model, COUNT(*), COALESCE(SUM("+params.costExpr()+"), 0) FROM request_logs"+where+" GROUP BY model ORDER BY model", args...)
	if err != nil {
		return nil, nil, fmt.Errorf("usage: model facet: %w", err)
	}
	defer rows.Close()
	models := make([]string, 0)
	totals := make(map[string]FacetTotal)
	for rows.Next() {
		var model string
		var total FacetTotal
		if err := rows.Scan(&model, &total.Requests, &total.Cost); err != nil {
			return nil, nil, fmt.Errorf("usage: model facet scan: %w", err)
		}
		if model == "" {
			continue
		}
		models = append(models, model)
		totals[model] = total
	}
	return models, totals, rows.Err()
}

func queryDistinct(db *sql.DB, column string, params LogQueryParams) ([]string, error) {
	where, args := buildWhereClause(params)
	q := fmt.Sprintf("SELECT DISTINCT %s FROM request_logs%s ORDER BY %s", column, where, column)
	rows, err := db.Query(q, args...)
	if err != nil {
		log.Warnf("usage: distinct %s query failed: %v", column, err)
		return nil, fmt.Errorf("usage: distinct %s: %w", column, err)
	}
	defer rows.Close()

	result := make([]string, 0)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			log.Warnf("usage: distinct %s scan failed: %v", column, err)
			return nil, err
		}
		if v != "" {
			result = append(result, v)
		}
	}
	return result, nil
}

// queryDistinctChannelRows returns account-level channel options.
// Rows with auth_subject_id collapse onto one option (provider-scoped account).
// Orphan rows without subject keep auth_index/channel_name legacy options.
func queryDistinctChannelRows(db *sql.DB, params LogQueryParams) ([]ChannelFilterOption, error) {
	where, args := buildWhereClause(params)
	// Aggregate channel_name/auth_index with MAX so PostgreSQL accepts subject-level
	// collapse (only subject is a real grouping key when subject is non-empty).
	q := `
		SELECT
			trim(coalesce(auth_subject_id, '')) AS auth_subject_id,
			MAX(trim(coalesce(channel_name, ''))) AS channel_name,
			MAX(trim(coalesce(auth_index, ''))) AS auth_index,
			MAX(trim(coalesce(source, ''))) AS source,
			MAX(trim(coalesce(model, ''))) AS model,
			COUNT(*) AS requests,
			COALESCE(SUM(` + params.costExpr() + `), 0) AS cost
		FROM request_logs` + where + `
		GROUP BY
			trim(coalesce(auth_subject_id, '')),
			CASE
				WHEN trim(coalesce(auth_subject_id, '')) <> '' THEN ''
				ELSE trim(coalesce(channel_name, ''))
			END,
			CASE
				WHEN trim(coalesce(auth_subject_id, '')) <> '' THEN ''
				ELSE trim(coalesce(auth_index, ''))
			END
		ORDER BY channel_name, auth_subject_id, auth_index`
	rows, err := db.Query(q, args...)
	if err != nil {
		log.Warnf("usage: distinct channel rows query failed: %v", err)
		return nil, fmt.Errorf("usage: distinct channel rows: %w", err)
	}
	defer rows.Close()

	result := make([]ChannelFilterOption, 0)
	seenSubject := make(map[string]struct{})
	for rows.Next() {
		var subjectID, channelName, authIndex, source, model string
		var total FacetTotal
		if err := rows.Scan(&subjectID, &channelName, &authIndex, &source, &model, &total.Requests, &total.Cost); err != nil {
			log.Warnf("usage: distinct channel rows scan failed: %v", err)
			return nil, err
		}
		subjectID = strings.TrimSpace(subjectID)
		channelName = strings.TrimSpace(channelName)
		authIndex = strings.TrimSpace(authIndex)
		source = strings.TrimSpace(source)
		model = strings.TrimSpace(model)
		if subjectID == "" && channelName == "" && authIndex == "" {
			continue
		}
		provider, authType := InferChannelDisplayMeta(channelName, source, model, "")
		if subjectID != "" {
			if _, ok := seenSubject[subjectID]; ok {
				continue
			}
			seenSubject[subjectID] = struct{}{}
			label := channelName
			if label == "" {
				label = subjectID
			}
			result = append(result, ChannelFilterOption{
				Value:         subjectID,
				Label:         label,
				AuthIndex:     authIndex,
				AuthSubjectID: subjectID,
				Provider:      provider,
				AuthType:      authType,
				Total:         total,
			})
			continue
		}
		label := channelName
		if label == "" {
			label = authIndex
		}
		value := authIndex
		if value == "" {
			value = channelName
		}
		result = append(result, ChannelFilterOption{
			Value:     value,
			Label:     label,
			AuthIndex: authIndex,
			Provider:  provider,
			AuthType:  authType,
			Total:     total,
		})
	}
	return result, rows.Err()
}

func queryDistinctStatuses(db *sql.DB, params LogQueryParams) ([]string, error) {
	where, args := buildWhereClause(params)
	rows, err := db.Query("SELECT DISTINCT failed FROM request_logs"+where+" ORDER BY failed", args...)
	if err != nil {
		return nil, fmt.Errorf("usage: distinct statuses: %w", err)
	}
	defer rows.Close()

	result := make([]string, 0, 2)
	for rows.Next() {
		var failed int
		if err := rows.Scan(&failed); err != nil {
			return nil, err
		}
		if failed == 0 {
			result = append(result, "success")
		} else {
			result = append(result, "failed")
		}
	}
	return result, rows.Err()
}
