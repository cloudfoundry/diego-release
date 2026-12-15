package uaa

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// ListAllUserAttributes returns the projected user objects as supplied by UAA,
// including literal dotted keys such as "emails.value".
func (a *API) ListAllUserAttributes(filter, sortBy, attributes string, sortOrder SortOrder) ([]json.RawMessage, error) {
	return listAllSCIM[json.RawMessage](a, UsersEndpoint, filter, sortBy, attributes, sortOrder)
}

// ListAllGroupAttributes returns the projected group objects as supplied by UAA,
// including literal dotted keys such as "meta.created".
func (a *API) ListAllGroupAttributes(filter, sortBy, attributes string, sortOrder SortOrder) ([]json.RawMessage, error) {
	return listAllSCIM[json.RawMessage](a, GroupsEndpoint, filter, sortBy, attributes, sortOrder)
}

func listSCIMPage[T any](a *API, endpoint, filter, sortBy, attributes string, sortOrder SortOrder, startIndex, itemsPerPage int) ([]T, Page, error) {
	u := urlWithPath(*a.TargetURL, endpoint)
	query := url.Values{}
	if filter != "" {
		query.Set("filter", filter)
	}
	if attributes != "" {
		query.Set("attributes", attributes)
	}
	if sortBy != "" {
		query.Set("sortBy", sortBy)
	}
	if sortOrder != "" {
		query.Set("sortOrder", string(sortOrder))
	}
	if startIndex == 0 {
		startIndex = 1
	}
	if itemsPerPage == 0 {
		itemsPerPage = 100
	}
	query.Set("startIndex", strconv.Itoa(startIndex))
	query.Set("count", strconv.Itoa(itemsPerPage))
	u.RawQuery = query.Encode()

	var response struct {
		Page
		Resources []T `json:"resources"`
	}
	if err := a.doJSON(http.MethodGet, &u, nil, &response, true); err != nil {
		return nil, Page{}, err
	}
	return response.Resources, response.Page, nil
}

func listAllSCIM[T any](a *API, endpoint, filter, sortBy, attributes string, sortOrder SortOrder) ([]T, error) {
	startIndex, count := 1, 100
	var results []T
	for {
		items, page, err := listSCIMPage[T](a, endpoint, filter, sortBy, attributes, sortOrder, startIndex, count)
		if err != nil {
			return nil, err
		}
		results = append(results, items...)

		next := page.StartIndex + page.ItemsPerPage
		if next > page.TotalResults || (len(items) == 0 && page.TotalResults == 0) {
			return results, nil
		}
		if page.ItemsPerPage <= 0 || next <= startIndex {
			return nil, fmt.Errorf("invalid pagination from %s: startIndex=%d, itemsPerPage=%d, totalResults=%d", endpoint, page.StartIndex, page.ItemsPerPage, page.TotalResults)
		}
		startIndex, count = next, page.ItemsPerPage
	}
}
