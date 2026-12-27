package orbit

import (
	"errors"
	"net/http"
)

func vergePipe() string { return "" }
func vergeRequest(*http.Request) (*http.Response, error) {
	return nil, errors.New("请使用本机控制端口")
}
