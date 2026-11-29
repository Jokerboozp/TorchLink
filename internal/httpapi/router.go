package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

type routerHandler func(*routerContext)

type routerMap map[string]any

type routeEntry struct {
	Method string
	Path   string
}

type routeParam struct {
	key   string
	value string
}

type registeredRoute struct {
	method   string
	pattern  string
	handlers []routerHandler
}

type routeNode struct {
	static     map[string]*routeNode
	paramChild *routeNode
	paramName  string
	methods    map[string]*registeredRoute
}

func newRouteNode() *routeNode {
	return &routeNode{
		static:  map[string]*routeNode{},
		methods: map[string]*registeredRoute{},
	}
}

type routerEngine struct {
	HandleMethodNotAllowed bool
	RedirectTrailingSlash  bool

	middlewares []routerHandler
	noRoute     []routerHandler
	noMethod    []routerHandler
	root        *routeNode
	entries     []routeEntry
}

func newRouter() *routerEngine {
	return &routerEngine{root: newRouteNode()}
}

func (e *routerEngine) Use(middleware ...routerHandler) {
	e.middlewares = append(e.middlewares, middleware...)
}

func (e *routerEngine) NoRoute(handlers ...routerHandler) {
	e.noRoute = handlers
}

func (e *routerEngine) NoMethod(handlers ...routerHandler) {
	e.noMethod = handlers
}

func (e *routerEngine) GET(pattern string, handlers ...routerHandler) {
	e.Handle(http.MethodGet, pattern, handlers...)
}

func (e *routerEngine) POST(pattern string, handlers ...routerHandler) {
	e.Handle(http.MethodPost, pattern, handlers...)
}

func (e *routerEngine) PUT(pattern string, handlers ...routerHandler) {
	e.Handle(http.MethodPut, pattern, handlers...)
}

func (e *routerEngine) DELETE(pattern string, handlers ...routerHandler) {
	e.Handle(http.MethodDelete, pattern, handlers...)
}

func (e *routerEngine) Handle(method, pattern string, handlers ...routerHandler) {
	segments, ok := splitPathSegments(pattern)
	if !ok {
		panic("invalid route pattern: " + pattern)
	}
	node := e.root
	for _, seg := range segments {
		if strings.HasPrefix(seg, ":") {
			name := seg[1:]
			if node.paramChild == nil {
				node.paramChild = newRouteNode()
				node.paramChild.paramName = name
			}
			node = node.paramChild
		} else {
			next := node.static[seg]
			if next == nil {
				next = newRouteNode()
				node.static[seg] = next
			}
			node = next
		}
	}
	node.methods[method] = &registeredRoute{
		method:   method,
		pattern:  pattern,
		handlers: append([]routerHandler(nil), handlers...),
	}
	e.entries = append(e.entries, routeEntry{Method: method, Path: pattern})
}

func (e *routerEngine) Routes() []routeEntry {
	return append([]routeEntry(nil), e.entries...)
}

func (e *routerEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rw := &routerResponseWriter{ResponseWriter: w, status: http.StatusOK}
	c := &routerContext{
		Writer:  rw,
		Request: r,
		index:   -1,
	}
	route, params, pathMatched := e.match(r.Method, r.URL.Path)
	switch {
	case route != nil:
		c.fullPath = route.pattern
		c.params = params
		// Align param names with the matched route's own :param names in case
		// sibling routes share a param node with different parameter names.
		if len(params) > 0 {
			alignParamNames(route.pattern, c.params)
		}
		c.handlers = combineHandlers(e.middlewares, route.handlers)
	case pathMatched && e.HandleMethodNotAllowed && len(e.noMethod) > 0:
		c.handlers = combineHandlers(e.middlewares, e.noMethod)
	case len(e.noRoute) > 0:
		c.handlers = combineHandlers(e.middlewares, e.noRoute)
	default:
		c.handlers = combineHandlers(e.middlewares, []routerHandler{func(ctx *routerContext) {
			http.NotFound(ctx.Writer, ctx.Request)
		}})
	}
	c.Next()
}

func combineHandlers(a, b []routerHandler) []routerHandler {
	out := make([]routerHandler, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

func alignParamNames(pattern string, params []routeParam) {
	segs, ok := splitPathSegments(pattern)
	if !ok {
		return
	}
	idx := 0
	for _, seg := range segs {
		if strings.HasPrefix(seg, ":") && idx < len(params) {
			params[idx].key = seg[1:]
			idx++
		}
	}
}

func (e *routerEngine) match(method, path string) (*registeredRoute, []routeParam, bool) {
	segments, ok := splitPathSegments(path)
	if !ok {
		return nil, nil, false
	}
	var params []routeParam
	var anyMethod bool
	route := matchNode(e.root, segments, 0, method, &params, &anyMethod)
	return route, params, anyMethod
}

func matchNode(node *routeNode, segments []string, idx int, method string, params *[]routeParam, anyMethod *bool) *registeredRoute {
	if idx == len(segments) {
		if len(node.methods) > 0 {
			*anyMethod = true
		}
		if r := node.methods[method]; r != nil {
			return r
		}
		return nil
	}
	seg := segments[idx]
	if seg == "" {
		return nil
	}
	if next := node.static[seg]; next != nil {
		if r := matchNode(next, segments, idx+1, method, params, anyMethod); r != nil {
			return r
		}
	}
	if next := node.paramChild; next != nil {
		savedLen := len(*params)
		*params = append(*params, routeParam{key: next.paramName, value: seg})
		if r := matchNode(next, segments, idx+1, method, params, anyMethod); r != nil {
			return r
		}
		*params = (*params)[:savedLen]
	}
	return nil
}

// splitPathSegments splits a clean URL path without normalizing trailing
// slashes, so "/a/b/" does not match "/a/b".
func splitPathSegments(path string) ([]string, bool) {
	if path == "" || path[0] != '/' {
		return nil, false
	}
	if path == "/" {
		return nil, true
	}
	if strings.HasSuffix(path, "/") {
		return nil, false
	}
	parts := strings.Split(path[1:], "/")
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
	}
	return parts, true
}

func wrapHTTPHandler(h http.Handler) routerHandler {
	return func(c *routerContext) {
		h.ServeHTTP(c.Writer, c.Request)
	}
}

type routerContext struct {
	Writer   *routerResponseWriter
	Request  *http.Request
	params   []routeParam
	fullPath string
	handlers []routerHandler
	index    int
}

func (c *routerContext) Next() {
	c.index++
	for c.index < len(c.handlers) {
		c.handlers[c.index](c)
		c.index++
	}
}

func (c *routerContext) Abort() {
	c.index = len(c.handlers)
}

func (c *routerContext) FullPath() string {
	return c.fullPath
}

func (c *routerContext) Param(name string) string {
	for _, p := range c.params {
		if p.key == name {
			return p.value
		}
	}
	return ""
}

func (c *routerContext) GetHeader(key string) string {
	return c.Request.Header.Get(key)
}

func (c *routerContext) Header(key, value string) {
	if value == "" {
		c.Writer.Header().Del(key)
		return
	}
	c.Writer.Header().Set(key, value)
}

func (c *routerContext) Status(code int) {
	c.Writer.WriteHeader(code)
}

func (c *routerContext) JSON(code int, obj any) {
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.Writer.WriteHeader(code)
	_ = json.NewEncoder(c.Writer).Encode(obj)
}

func (c *routerContext) String(code int, body string) {
	c.Writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.Writer.WriteHeader(code)
	_, _ = io.WriteString(c.Writer, body)
}

type routerResponseWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (w *routerResponseWriter) WriteHeader(code int) {
	if w.written {
		return
	}
	w.status = code
	w.written = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *routerResponseWriter) Write(b []byte) (int, error) {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *routerResponseWriter) Status() int {
	return w.status
}

func (w *routerResponseWriter) Flush() {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *routerResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
