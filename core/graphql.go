// Minimal GraphQL client for the ported backend operations, mirroring
// curator/graphql/client.py: POST {"query", "variables"} to {base}/graphql,
// JSON response parsed into an ordered value; errors and missing data raise
// like the Python GraphQLError paths.
package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Query documents, byte-identical to plugin/backend.py.
const settingsQuery = `
query CuratorPluginSettings {
  configuration { plugins(include: ["stash-curator"]) }
}
`
const runtimeQuery = `
query CuratorPluginRuntime {
  version { version }
  jobQueue { id status description progress startTime }
  configuration { general { stashBoxes { endpoint api_key } } }
}
`
const stashBoxesQuery = `
query CuratorStashBoxes {
  configuration { general { stashBoxes { endpoint api_key name } } }
}
`
const externalLinksStateQuery = `
query CuratorExternalLinksState($endpoint: String!) {
  scenes: findScenes(
    scene_filter: {stash_id_endpoint: {endpoint: $endpoint, modifier: NOT_NULL}}
    filter: {page: 1, per_page: 1, sort: "updated_at", direction: DESC}
  ) { count scenes { updated_at } }
  performers: findPerformers(
    performer_filter: {stash_id_endpoint: {
      endpoint: $endpoint, modifier: NOT_NULL
    }}
    filter: {page: 1, per_page: 1, sort: "updated_at", direction: DESC}
  ) { count performers { updated_at } }
  studios: findStudios(
    studio_filter: {stash_id_endpoint: {
      endpoint: $endpoint, modifier: NOT_NULL
    }}
    filter: {page: 1, per_page: 1, sort: "updated_at", direction: DESC}
  ) { count studios { updated_at } }
}
`
const externalLinksQuery = `
query CuratorExternalLinks($page: Int!, $perPage: Int!, $endpoint: String!) {
  scenes: findScenes(
    scene_filter: {stash_id_endpoint: {endpoint: $endpoint, modifier: NOT_NULL}}
    filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}
  ) {
    count
    scenes {
      id stash_ids { endpoint stash_id }
      files { fingerprints { type value } }
    }
  }
  performers: findPerformers(
    performer_filter: {stash_id_endpoint: {
      endpoint: $endpoint, modifier: NOT_NULL
    }}
    filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}
  ) { count performers { id stash_ids { endpoint stash_id } } }
  studios: findStudios(
    studio_filter: {stash_id_endpoint: {
      endpoint: $endpoint, modifier: NOT_NULL
    }}
    filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}
  ) { count studios { id stash_ids { endpoint stash_id } } }
}
`

// externalLinksChangedQuery is externalLinksQuery limited to entities
// updated after each kind's RFC3339 timestamp (Stash reads other formats in
// its local timezone).
const externalLinksChangedQuery = `
query CuratorExternalLinksChanged(
  $page: Int!, $perPage: Int!, $endpoint: String!,
  $sceneSince: String!, $performerSince: String!, $studioSince: String!
) {
  scenes: findScenes(
    scene_filter: {
      stash_id_endpoint: {endpoint: $endpoint, modifier: NOT_NULL}
      updated_at: {value: $sceneSince, modifier: GREATER_THAN}
    }
    filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}
  ) {
    count
    scenes {
      id stash_ids { endpoint stash_id }
      files { fingerprints { type value } }
    }
  }
  performers: findPerformers(
    performer_filter: {
      stash_id_endpoint: {endpoint: $endpoint, modifier: NOT_NULL}
      updated_at: {value: $performerSince, modifier: GREATER_THAN}
    }
    filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}
  ) { count performers { id stash_ids { endpoint stash_id } } }
  studios: findStudios(
    studio_filter: {
      stash_id_endpoint: {endpoint: $endpoint, modifier: NOT_NULL}
      updated_at: {value: $studioSince, modifier: GREATER_THAN}
    }
    filter: {page: $page, per_page: $perPage, sort: "id", direction: ASC}
  ) { count studios { id stash_ids { endpoint stash_id } } }
}
`

// StashDB query documents, byte-identical to curator/expand.py.
const stashdbScenesQuery = `
query CuratorExpandScenes($input: SceneQueryInput!) {
  queryScenes(input: $input) {
    count
    scenes {
      id title release_date production_date duration details updated
      studio { id name images { url width height } }
      tags { id name }
      images { url width height }
      fingerprints { hash algorithm duration }
      performers { performer {
        id name gender birth_date ethnicity eye_color hair_color height cup_size band_size
        waist_size hip_size breast_type tattoos { location } piercings { location }
        images { url width height }
      } }
    }
  }
}
`
const stashdbPerformersQuery = `
query CuratorSimilarPerformers($input: PerformerQueryInput!) {
  queryPerformers(input: $input) {
    performers {
      id name gender birth_date ethnicity eye_color hair_color height cup_size band_size
      waist_size hip_size breast_type scene_count tattoos { location } piercings { location }
      images { url width height }
    }
  }
}
`
const stashdbPerformerSearchQuery = `
query CuratorPerformerSearch($input: PerformerQueryInput!) {
  queryPerformers(input: $input) {
    performers {
      id name aliases disambiguation scene_count
      images { url width height }
    }
  }
}
`

const stashdbStudioSearchQuery = `
query CuratorStudioSearch($input: StudioQueryInput!) {
  queryStudios(input: $input) {
    studios { id name parent { id name } }
  }
}
`

const stashdbStudioExactQuery = `
query CuratorStudioExact($name: String!) {
  findStudio(name: $name) { id name parent { id name } }
}
`

// graphqlOperationName mirrors curator.graphql.client._operation_name.
func graphqlOperationName(document string) string {
	re := regexp.MustCompile(`\b(?:query|mutation)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	if match := re.FindStringSubmatch(document); match != nil {
		return match[1]
	}
	return "anonymous"
}

// stashConnection mirrors backend.py's _stash_connection: scheme://host:port
// plus the Cookie header from the session.
func stashConnection(payload jVal) (string, map[string]string) {
	server := payload.get("server_connection")
	host := "127.0.0.1"
	if h := server.get("Host"); h.kind == jStr && h.s != "" {
		host = h.s
	}
	if host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	scheme := "http"
	if s := server.get("Scheme"); s.kind == jStr && s.s != "" {
		scheme = s.s
	}
	port := "9999"
	if p := server.get("Port"); p.kind != jNull {
		port = fmt.Sprintf("%d", pythonInt(p))
	}
	headers := map[string]string{}
	cookie := server.get("SessionCookie")
	if cookie.kind == jObj {
		name := cookie.get("Name")
		value := cookie.get("Value")
		if name.kind == jStr && name.s != "" && value.kind == jStr && value.s != "" {
			headers["Cookie"] = name.s + "=" + value.s
		}
	}
	return fmt.Sprintf("%s://%s:%s", scheme, host, port), headers
}

// pluginSettings mirrors backend.py's _settings: the stash-curator plugin
// settings from the SETTINGS_QUERY, or {} when anything fails.
func pluginSettings(payload jVal) jVal {
	base, headers := stashConnection(payload)
	data, err := graphqlQuery(base, headers, settingsQuery, jvNull())
	if err != nil {
		return jvObj()
	}
	settings := data.get("configuration").get("plugins").get("stash-curator")
	if settings.kind == jObj {
		return settings
	}
	return jvObj()
}

// stashTransport reaches Stash without a proxy. Stash exports its own proxy
// setting as HTTP_PROXY to plugins, with a default NO_PROXY of only private
// ranges, and a container may set HTTP_PROXY with no NO_PROXY at all; a Stash
// listening on a non-loopback address was then reached through the proxy,
// which dropped the request ("Post .../graphql: EOF"). The server_connection
// address is always Stash's own listener on this machine.
var stashTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return transport
}()

// graphqlQuery POSTs one query and returns the response data object,
// mirroring GraphQLClient._send: errors raise, data must be an object. When
// an operation trace is active, the call records a "stash" span named after
// the query operation, like the Python client's span() wrapper.
func graphqlQuery(base string, headers map[string]string, query string, variables jVal) (jVal, error) {
	return graphqlQueryCat(base, headers, query, variables, "stash")
}

// graphqlQueryCat is graphqlQuery with an explicit span category; StashDB
// queries record "stashdb" spans (GraphQLClient's profile_category).
func graphqlQueryCat(base string, headers map[string]string, query string, variables jVal, category string) (jVal, error) {
	return graphqlRequest(base, headers, query, variables, category, 0)
}

// graphqlWrite sends one Stash mutation with its own time limit, for writes
// whose time Stash spends mostly in other plugins' hooks.
func graphqlWrite(base string, headers map[string]string, query string, variables jVal, timeout time.Duration) (jVal, error) {
	return graphqlRequest(base, headers, query, variables, "stash", timeout)
}

// isRequestTimeout reports whether a request gave up waiting for an answer.
// The server may still have done the work.
func isRequestTimeout(err error) bool {
	var failed *requestError
	return errors.As(err, &failed) && failed.cause != nil && classifyNetworkError(failed.cause) == "timeout"
}

// graphqlRequest is graphqlQueryCat with a time limit; zero picks the
// category's default.
func graphqlRequest(base string, headers map[string]string, query string, variables jVal, category string, limit time.Duration) (jVal, error) {
	started := int64(0)
	if t := currentTrace(); t != nil {
		started = time.Now().UnixNano()
	}
	start := time.Now()
	base = strings.TrimRight(base, "/")
	url := base
	if !strings.HasSuffix(base, "/graphql") {
		url = base + "/graphql"
	}
	body := `{"query":` + marshalJSONString(query) + `,"variables":` + variables.marshalCompact() + `}`
	mutation := graphqlIsMutation(query)
	attempt := func() (jVal, *requestError) {
		failure := &requestError{
			server:    requestServer(category, url),
			operation: graphqlOperationName(query),
		}
		req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
		if err != nil {
			failure.cause = err
			return jvNull(), failure
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		if !mutation {
			// An empty Idempotency-Key is never sent; it lets the transport
			// replay a query whose reused keep-alive connection the server had
			// already closed, which otherwise surfaces as a bare EOF.
			req.Header["Idempotency-Key"] = nil
		}
		timeout := 30 * time.Second
		if category == "stashdb" {
			// External discovery queries can take longer than local Stash requests.
			timeout = 90 * time.Second
		}
		if limit > 0 {
			timeout = limit
		}
		client := &http.Client{Timeout: timeout}
		if category == "stash" {
			client.Transport = stashTransport
		}
		resp, err := client.Do(req)
		if err != nil {
			failure.cause = err
			return jvNull(), failure
		}
		defer resp.Body.Close()
		failure.status = resp.StatusCode
		failure.contentType = resp.Header.Get("Content-Type")
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			failure.cause = err
			return jvNull(), failure
		}
		if t := currentTrace(); t != nil {
			t.record(category, graphqlOperationName(query), started, time.Now().UnixNano()-started, jvNull())
		}
		failure.snippet = bodySnippet(raw)
		payload, err := parseJSON(raw)
		// GraphQL servers report errors in the body, with HTTP 200 or a 4xx
		// status; the errors array is the more useful message either way.
		if err == nil && payload.kind == jObj {
			if errs := payload.get("errors"); errs.kind != jNull {
				failure.problem = "GraphQL error: " + errs.marshalCompact()
				failure.snippet = ""
				return jvNull(), failure
			}
		}
		switch {
		case resp.StatusCode < 200 || resp.StatusCode > 299:
			failure.problem = "returned an error status"
			return jvNull(), failure
		case err != nil:
			failure.problem = "returned invalid JSON"
			return jvNull(), failure
		case payload.kind != jObj:
			failure.problem = "returned a non-object GraphQL response"
			return jvNull(), failure
		}
		data := payload.get("data")
		if data.kind != jObj {
			failure.problem = "GraphQL response has no data object"
			return jvNull(), failure
		}
		return data, nil
	}
	for tries := 1; ; tries++ {
		data, failed := attempt()
		if failed == nil {
			return data, nil
		}
		failed.attempts = tries
		failed.elapsed = time.Since(start)
		if mutation || tries >= len(requestRetryDelays)+1 || !failed.retryable() {
			recordRequestFailure(failed)
			return jvNull(), failed
		}
		warnLog(fmt.Sprintf("Curator: retrying %s %s after %s", failed.server, failed.operation, failed.kind()))
		time.Sleep(requestRetryDelays[tries-1])
	}
}

// stashdbClient mirrors backend.py's _stashdb: query the configured Stash
// boxes, pick the one matching the stashdb.org endpoint, and require an API
// key. The returned base URL and key drive the StashDB queries; the span
// category for those queries is "stashdb".
//
// CURATOR_STASHDB_ENDPOINT (test-only, mirroring the CURATOR_CORE resolver
// seam) redirects the base URL to a local stub so the differential harness
// can pin every StashDB response without real network access.
func stashdbClient(payload jVal) (string, string, error) {
	base, headers := stashConnection(payload)
	data, err := graphqlQuery(base, headers, stashBoxesQuery, jvNull())
	if err != nil {
		return "", "", err
	}
	boxes := data.get("configuration").get("general").get("stashBoxes")
	if boxes.kind == jArr {
		for _, box := range boxes.arr {
			endpoint := strings.TrimRight(box.get("endpoint").asString(), "/")
			if !strings.EqualFold(endpoint, strings.TrimRight(stashdbEndpoint, "/")) {
				continue
			}
			if !box.get("api_key").truthy() {
				continue
			}
			url := box.get("endpoint").asString()
			if override := os.Getenv("CURATOR_STASHDB_ENDPOINT"); override != "" {
				url = override
			}
			return url, box.get("api_key").asString(), nil
		}
	}
	return "", "", errors.New("configure the selected Stash-box endpoint with an API key in Stash settings")
}

// stashdbQuery executes one StashDB query with the ApiKey header, recording
// a "stashdb" span, mirroring GraphQLClient(endpoint, api_key=...,
// profile_category="stashdb").execute.
func stashdbQuery(baseURL, apiKey, query string, variables jVal) (jVal, error) {
	if isThePornDB(stashdbEndpoint) {
		return thePornDBQuery(baseURL, apiKey, query, variables)
	}
	headers := map[string]string{"ApiKey": apiKey}
	return graphqlQueryCat(baseURL, headers, query, variables, "stashdb")
}
