// Video quality per file (width, height, bitrate) and the minimum-quality
// setting that keeps low-resolution scenes out of recommendations.
package main

import (
	"context"
	"database/sql"
	"fmt"
)

// fileQualityTask reads resolutions for files synced before Curator stored
// them. It only fills columns; eligibility reads them at request time, so no
// model rebuild follows.
const fileQualityTask = "file-quality"

// fileQualityReadyKey marks that every source_file row synced before
// migration 0055 has had its dimensions filled in from Stash.
const fileQualityReadyKey = "file_quality_ready"

// minVideoHeightChoices are the accepted min_video_height values; 0 is Any.
var minVideoHeightChoices = []int64{0, 480, 720, 1080, 2160}

const fileQualityPageQuery = `
query CuratorFileQuality($page: Int!, $perPage: Int!) {
  findScenes(filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}) {
    count
    scenes { id files { id width height bit_rate } }
  }
}
`

// syncFileDimension reads a non-negative integer Stash file field.
func syncFileDimension(value jVal) *int64 {
	if value.kind != jNum {
		return nil
	}
	n, err := pythonIntErr(value)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

// meetsMinHeight reports whether a file reaches the resolution class
// minHeight ("720p" = 720). The short side decides, so portrait video
// counts like landscape; a long side of a 16:9 frame at that class also
// counts, so letterboxed 1920x800 is still 1080p. Unknown dimensions pass:
// Curator never hides a scene for quality it has not seen.
func meetsMinHeight(width, height sql.NullInt64, minHeight int64) bool {
	if minHeight <= 0 || !width.Valid || !height.Valid {
		return true
	}
	short, long := width.Int64, height.Int64
	if short > long {
		short, long = long, short
	}
	return short >= minHeight || long*9 >= minHeight*16
}

// minVideoHeight reads the min_video_height setting (0 when unset).
func minVideoHeight(db dbx) (int64, error) {
	config, err := sidecarConfig(db)
	if err != nil {
		return 0, err
	}
	value := config.get("config").get("min_video_height")
	if value.kind != jNum {
		return 0, nil
	}
	return pythonInt(value), nil
}

// fileQualityWanted: a quality floor is set, for everything or in a mood.
func fileQualityWanted(db dbx) (bool, error) {
	minHeight, err := minVideoHeight(db)
	if err != nil || minHeight > 0 {
		return err == nil, err
	}
	config, err := sidecarConfig(db)
	if err != nil {
		return false, err
	}
	for _, mood := range config.get("config").get("moods").arr {
		if ranges, err := readMoodRanges(mood); err == nil && ranges.minHeight > 0 {
			return true, nil
		}
	}
	return false, nil
}

// ensureFileQuality queues fileQualityTask once a quality floor is set and
// resolutions have not been read yet, so changing the setting is enough:
// without it nothing is hidden until the next Sync and build. A job started
// in the last six hours (queued, running, done or failed) is not repeated.
func ensureFileQuality(pluginDir string, payload, settings jVal, db dbx) {
	if wanted, err := fileQualityWanted(db); err != nil || !wanted {
		return
	}
	if ready, err := scanExists(db, `SELECT 1 FROM application_meta WHERE key=?`, fileQualityReadyKey); err != nil || ready {
		return
	}
	if recent, err := scanExists(db, `SELECT 1 FROM curator_job WHERE job_type=? AND started_at_ms>?`,
		fileQualityTask, nowMs()-6*3_600_000); err != nil || recent {
		return
	}
	if _, err := runTaskBody(pluginDir, payload, fileQualityTask, settings); err != nil {
		warnLog(fmt.Sprintf("Could not start reading video resolutions: %v", err))
	}
}

// backfillFileQuality fills width, height and bit_rate for files synced
// before Curator stored them. Unchanged scenes are never rewritten by the
// sync, so without this an existing library would stay unknown. Runs once,
// and only after a quality floor is set: nobody else needs the data.
func backfillFileQuality(db dbx, base string, headers map[string]string, progress func(processed, total int)) error {
	wanted, err := fileQualityWanted(db)
	if err != nil || !wanted {
		return err
	}
	ready, err := scanExists(db, `SELECT 1 FROM application_meta WHERE key=?`, fileQualityReadyKey)
	if err != nil || ready {
		return err
	}
	const perPage = 1000
	for page := int64(1); ; page++ {
		data, err := graphqlQuery(base, headers, fileQualityPageQuery,
			jvObj(jvKey("page", jvInt(page)), jvKey("perPage", jvInt(perPage))))
		if err != nil {
			return err
		}
		root := data.get("findScenes")
		if root.get("scenes").kind != jArr || root.get("count").kind != jNum {
			return fmt.Errorf("Stash did not return scene file details")
		}
		scenes := root.get("scenes").arr
		err = withTxn(db, func(conn *sql.Conn) error {
			for _, scene := range scenes {
				for _, file := range scene.get("files").arr {
					if _, err := conn.ExecContext(context.Background(),
						`UPDATE source_file SET width=?, height=?, bit_rate=? WHERE file_id=?`,
						jvOptionalIntPtr(syncFileDimension(file.get("width"))),
						jvOptionalIntPtr(syncFileDimension(file.get("height"))),
						jvOptionalIntPtr(syncFileDimension(file.get("bit_rate"))),
						file.get("id").asString()); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		total := pythonInt(root.get("count"))
		if progress != nil {
			progress(int(min(page*perPage, total)), int(total))
		}
		if len(scenes) < perPage || page*perPage >= total {
			break
		}
	}
	_, err = db.Exec(`INSERT INTO application_meta(key, value) VALUES (?, '1')
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fileQualityReadyKey)
	return err
}
