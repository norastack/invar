// Package mcpcmd implements `invar mcp`, serving the pure-stdlib MCP JSON-RPC 2.0
// governance server over stdio, streamable-http, or sse.
package mcpcmd

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	cmdutil "github.com/LiangNing7/invar/internal/invar/cmd/util"
	"github.com/LiangNing7/invar/internal/invar/mcpserver"
	"github.com/LiangNing7/invar/pkg/report"
)

func init() {
	cmdutil.Register(cmdutil.GroupAI, NewCommand)
}

// NewCommand constructs `invar mcp`.
func NewCommand(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var transport string
	var addr string
	var token string

	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Start the Invar Model Context Protocol (MCP) server (stdio | streamable-http | sse)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if token == "" {
				token = os.Getenv("INVAR_MCP_TOKEN")
			}
			srv := mcpserver.New(mcpserver.Config{
				Engine:      f.Engine(),
				WorkDir:     f.WorkDir(),
				BearerToken: token,
			})

			switch strings.ToLower(strings.TrimSpace(transport)) {
			case "stdio", "":
				return srv.ServeStdio(cmd.Context(), ioStreams.In, ioStreams.Out)

			case "streamable-http", "http", "sse":
				httpSrv := &http.Server{
					Addr:              addr,
					Handler:           srv.HTTPHandler(),
					ReadHeaderTimeout: 10 * time.Second,
				}
				errCh := make(chan error, 1)
				go func() {
					fmt.Fprintf(ioStreams.ErrOut, "Invar MCP server (%s) listening on %s\n", transport, addr)
					errCh <- httpSrv.ListenAndServe()
				}()
				select {
				case <-cmd.Context().Done():
					_ = httpSrv.Close()
					return nil
				case err := <-errCh:
					if err != nil && err != http.ErrServerClosed {
						return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: err.Error()}
					}
					return nil
				}

			default:
				return &cmdutil.ExitError{Code: report.ExitIncomplete, Msg: fmt.Sprintf("unsupported MCP transport %q (expected stdio, streamable-http, or sse)", transport)}
			}
		},
	}

	cmd.Flags().StringVar(&transport, "transport", "stdio", "MCP transport (stdio | streamable-http | sse)")
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8089", "Listen address for HTTP/SSE transports")
	cmd.Flags().StringVar(&token, "auth-token", "", "Optional Bearer authentication token for HTTP/SSE (or set INVAR_MCP_TOKEN)")
	return cmd
}
