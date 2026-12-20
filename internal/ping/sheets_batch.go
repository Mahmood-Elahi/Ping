package ping

import "strings"

// Bind IDs only from Google metadata and confirmed additions in this publication.
// Keep unmanaged IDs too, so an add reply cannot reassign one to a managed tab.
type sheetAccess map[int]Object

func (a sheetAccess) has(title string) bool {
	for _, props := range a {
		if props["title"] == title {
			return true
		}
	}
	return false
}

func (a sheetAccess) remember(props Object) bool {
	id := integer(props["sheetId"])
	title, _ := props["title"].(string)
	if id < 0 || a[id] != nil || strings.TrimSpace(title) == "" || a.has(title) {
		return false
	}
	for _, name := range managedTabs {
		if strings.EqualFold(strings.TrimSpace(title), name) && title != name {
			return false
		}
	}
	if contains(title, managedTabs...) {
		grid := obj(props["gridProperties"])
		if integer(grid["rowCount"]) < 1 || integer(grid["columnCount"]) < 1 {
			return false
		}
	}
	a[id] = props
	return true
}

func (a sheetAccess) managed(id int) bool {
	title, _ := a[id]["title"].(string)
	return contains(title, managedTabs...)
}

// Check the whole batch before the first authenticated write. Each request
// must have one operation with exactly the fields emitted for this phase.
func (a sheetAccess) allowedBatch(op string, requests []any) bool {
	added := map[string]bool{}
	resized := map[int]bool{}
	for _, item := range requests {
		req := obj(item)
		if len(req) != 1 {
			return false
		}
		if op == "add sheets" {
			add := obj(req["addSheet"])
			props := obj(add["properties"])
			title, _ := props["title"].(string)
			grid := obj(props["gridProperties"])
			if len(add) != 1 || len(props) != 2 || !contains(title, managedTabs...) || a.has(title) || added[title] ||
				len(grid) != 2 || integer(grid["rowCount"]) < 1 || integer(grid["columnCount"]) < 1 {
				return false
			}
			added[title] = true
			continue
		}
		if update := obj(req["updateSheetProperties"]); update != nil {
			props := obj(update["properties"])
			id := integer(props["sheetId"])
			grid := obj(props["gridProperties"])
			if len(update) != 2 || len(props) != 2 || !a.managed(id) || len(grid) == 0 {
				return false
			}
			if op == "format sheets" {
				if len(grid) != 1 || integer(grid["frozenRowCount"]) != 1 || update["fields"] != "gridProperties.frozenRowCount" {
					return false
				}
				continue
			}
			old := obj(a[id]["gridProperties"])
			var mask []string
			for _, key := range []string{"columnCount", "rowCount"} {
				if size, ok := grid[key]; ok {
					if integer(size) <= integer(old[key]) {
						return false
					}
					mask = append(mask, "gridProperties."+key)
				}
			}
			if resized[id] || len(mask) != len(grid) || update["fields"] != strings.Join(mask, ",") {
				return false
			}
			resized[id] = true
			continue
		}
		if op != "format sheets" || !a.allowedFormat(req) {
			return false
		}
	}
	return true
}

func (a sheetAccess) allowedFormat(req Object) bool {
	var r Object
	switch {
	case req["repeatCell"] != nil:
		x := obj(req["repeatCell"])
		if len(x) != 3 {
			return false
		}
		var expected string
		switch x["fields"] {
		case "userEnteredFormat.textFormat.bold":
			expected = `{"userEnteredFormat":{"textFormat":{"bold":true}}}`
		case "userEnteredFormat.verticalAlignment":
			expected = `{"userEnteredFormat":{"verticalAlignment":"TOP"}}`
		case "userEnteredFormat.wrapStrategy":
			expected = `{"userEnteredFormat":{"wrapStrategy":"WRAP"}}`
		default:
			return false
		}
		if compact(x["cell"]) != expected {
			return false
		}
		r = obj(x["range"])
	case req["setBasicFilter"] != nil:
		x := obj(req["setBasicFilter"])
		filter := obj(x["filter"])
		if len(x) != 1 || len(filter) != 1 {
			return false
		}
		r = obj(filter["range"])
	case req["updateDimensionProperties"] != nil:
		x := obj(req["updateDimensionProperties"])
		r = obj(x["range"])
		props := obj(x["properties"])
		start := integer(r["startIndex"])
		return a.managed(integer(r["sheetId"])) && len(x) == 3 && x["fields"] == "pixelSize" &&
			len(props) == 1 && integer(props["pixelSize"]) > 0 && len(r) == 4 &&
			(r["dimension"] == "COLUMNS" || r["dimension"] == "ROWS") &&
			start >= 0 && integer(r["endIndex"]) == start+1
	default:
		return false
	}
	return a.managed(integer(r["sheetId"])) && len(r) == 5 &&
		integer(r["startRowIndex"]) == 0 && integer(r["endRowIndex"]) > 0 &&
		integer(r["startColumnIndex"]) >= 0 && integer(r["endColumnIndex"]) > integer(r["startColumnIndex"])
}
