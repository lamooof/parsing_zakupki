package database

import "time"

var moscow = time.FixedZone("MSK", 3*60*60)

type DocumentCoverage struct {
	Total     int  `json:"total"`
	Available int  `json:"available"`
	Missing   int  `json:"missing"`
	Complete  bool `json:"complete"`
}

func Coverage(docs []Document) DocumentCoverage {
	var c DocumentCoverage
	for _, d := range docs {
		if d.Superseded {
			continue
		}
		c.Total++
		if d.Status == "downloaded" && (d.Path != "" || d.ObjectKey != "") && d.Size > 0 && d.SHA256 != "" {
			c.Available++
		}
	}
	c.Missing = c.Total - c.Available
	c.Complete = c.Total > 0 && c.Missing == 0
	return c
}
