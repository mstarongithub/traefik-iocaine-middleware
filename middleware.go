package traefikiocainemiddleware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
)

type Config struct {
	IocaineUnixSocket *string
	IocaineHttpUrl    *string
	Methods           []string
}

type Middleware struct {
	next   http.Handler
	name   string
	config *Config
	client *http.Client
}

func CreateConfig() *Config {
	tmp := "unix://run/iocaine/iocaine.socket"
	tmp2 := "http://iocaine:42069"
	return &Config{
		IocaineUnixSocket: &tmp,
		IocaineHttpUrl:    &tmp2,
		Methods:           []string{"GET", "HEAD"},
	}
}

func New(
	ctx context.Context,
	next http.Handler,
	config *Config,
	name string,
) (http.Handler, error) {
	if len(config.Methods) == 0 {
		return nil, errors.New("methods cannot be empty")
	}
	if config.IocaineHttpUrl == nil && config.IocaineUnixSocket == nil {
		return nil, errors.New("http url or unix socket must be set")
	}
	var client http.Client
	if config.IocaineUnixSocket != nil {
		client = http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					return net.Dial("unix", *config.IocaineUnixSocket)
				},
			},
		}
	}
	return &Middleware{
		next:   next,
		name:   name,
		config: config,
		client: &client,
	}, nil
}

func (m *Middleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !slices.Contains(m.config.Methods, r.Method) {
		m.next.ServeHTTP(w, r)
		return
	}
	// Copy body since read exhausts it
	var body []byte
	if r.Body != nil {
		reqBody, _ := io.ReadAll(r.Body)
		body = reqBody
		reqBodyReader := bytes.NewReader(reqBody)
		r.Body = io.NopCloser(reqBodyReader)
	}
	var resp *http.Response
	var err error
	// Send the exact request (with copy of body, since already exhausted by now) to iocaine
	if m.config.IocaineUnixSocket != nil {
		resp, err = m.client.Do(r)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, err)
			return
		}
	} else {
		req := r.Clone(context.Background())
		req.URL, err = url.Parse(*m.config.IocaineHttpUrl)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, err)
			return
		}
		resp, err = m.client.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, err)
			return
		}
	}
	if resp.StatusCode == 421 {
		// Ok from iocaine, send request (with copied body) to next target
		if body != nil {
			reqBodyReader := bytes.NewReader(body)
			r.Body = io.NopCloser(reqBodyReader)
		}
		m.next.ServeHTTP(w, r)
	} else {
		// Copy response from iocaine to output
		w.WriteHeader(resp.StatusCode)
		for k, v := range resp.Header {
			for _, v1 := range v {
				w.Header().Add(k, v1)
			}
		}
		io.Copy(w, resp.Body)
	}
}
