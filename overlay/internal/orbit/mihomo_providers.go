package orbit

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
)

type mihomoProvider struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Vehicle     string `json:"vehicle"`
	Count       int    `json:"count"`
	Updated     string `json:"updated"`
	Refreshable bool   `json:"refreshable"`
}

type mihomoProviderUpdate struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Confirm bool   `json:"confirm"`
}

func (c netController) providerList(ctx context.Context, kind string) ([]mihomoProvider, error) {
	if kind != "proxies" && kind != "rules" {
		return nil, errors.New("未知订阅类型")
	}
	var data struct {
		Providers map[string]struct {
			VehicleType, UpdatedAt string
			Proxies                []struct{}
			RuleCount              int
		}
	}
	if err := c.mihomoRequest(ctx, http.MethodGet, "/providers/"+kind, nil, &data); err != nil {
		return nil, err
	}
	if data.Providers == nil {
		return nil, errors.New("无法识别订阅列表")
	}
	rows := make([]mihomoProvider, 0, len(data.Providers))
	for name, p := range data.Providers {
		if !netValidName(name) || strings.EqualFold(p.VehicleType, "Compatible") {
			continue
		}
		count := p.RuleCount
		if kind == "proxies" {
			count = len(p.Proxies)
		}
		rows = append(rows, mihomoProvider{kind, name, p.VehicleType, count, p.UpdatedAt, strings.EqualFold(p.VehicleType, "HTTP")})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows, nil
}

func (c netController) mihomoProviders(ctx context.Context) (any, error) {
	var sources [2][]mihomoProvider
	var failures [2]error
	var wg sync.WaitGroup
	for i, kind := range []string{"proxies", "rules"} {
		wg.Go(func() { sources[i], failures[i] = c.providerList(ctx, kind) })
	}
	wg.Wait()
	if failures[0] != nil && failures[1] != nil {
		return nil, failures[0]
	}
	rows := make([]mihomoProvider, 0, len(sources[0])+len(sources[1]))
	rows = append(rows, sources[0]...)
	return map[string]any{"items": append(rows, sources[1]...), "partial": failures[0] != nil || failures[1] != nil}, nil
}

func (c netController) updateMihomoProvider(ctx context.Context, a mihomoProviderUpdate) error {
	if !a.Confirm || !netValidName(a.Name) {
		return errors.New("请确认更新指定订阅")
	}
	rows, err := c.providerList(ctx, a.Kind)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Name == a.Name && row.Refreshable {
			return c.mihomoRequest(ctx, http.MethodPut, "/providers/"+a.Kind+"/"+url.PathEscape(a.Name), nil, nil)
		}
	}
	return errors.New("找不到这个远程订阅，请重新读取")
}
