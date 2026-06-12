// synology-mcp — a Synology DSM *management* MCP server: list/get/create shared
// folders (DSM Web API) and read/set NFS exports (SSH). Read/write split from the
// read-only homelab-status-mcp on purpose.
//
// Smoke-test without an MCP client:
//
//	synology-mcp -list        # list shares
//	synology-mcp -nfs-list    # cat /etc/exports over SSH
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"synology-mcp/internal/synology"
)

type empty struct{}
type ShareView struct {
	Name    string `json:"name"`
	VolPath string `json:"vol_path"`
	Desc    string `json:"desc"`
}
type ListSharesOut struct {
	Shares []ShareView `json:"shares"`
}
type GetShareIn struct {
	Name string `json:"name" jsonschema:"shared folder name"`
}
type GetShareOut struct {
	Raw string `json:"raw"`
}
type CreateIn struct {
	Name        string `json:"name" jsonschema:"new shared folder name"`
	VolPath     string `json:"vol_path,omitempty" jsonschema:"volume path, default /volume1"`
	Description string `json:"description,omitempty"`
}
type CreateOut struct {
	Created string `json:"created"`
}
type NFSIn struct {
	Share        string `json:"share" jsonschema:"shared folder name"`
	ClientCIDR   string `json:"client_cidr" jsonschema:"allowed client, e.g. 10.0.0.0/24"`
	ReadWrite    bool   `json:"read_write,omitempty" jsonschema:"grant rw (default ro)"`
	NoRootSquash bool   `json:"no_root_squash,omitempty" jsonschema:"map remote root to root (default root_squash)"`
}
type NFSOut struct {
	Result string `json:"result"`
}
type NFSListOut struct {
	Exports string `json:"exports"`
}

func main() {
	list := flag.Bool("list", false, "list shares and exit")
	nfsList := flag.Bool("nfs-list", false, "list NFS exports and exit")
	create := flag.String("create", "", "CLI: create a shared folder and exit")
	del := flag.String("delete", "", "CLI: delete a shared folder + its NFS export and exit")
	setnfs := flag.String("setnfs", "", "CLI: set an NFS export for a share and exit")
	cidr := flag.String("cidr", "10.0.0.0/24", "client CIDR for -setnfs")
	rw := flag.Bool("rw", false, "read-write for -setnfs")
	nrs := flag.Bool("nrs", false, "no_root_squash for -setnfs")
	flag.Parse()

	c, err := synology.FromEnv()
	must(err)

	if *list {
		sh, err := c.ListShares()
		must(err)
		for _, s := range sh {
			fmt.Printf("%-22s %-10s %s\n", s.Name, s.VolPath, s.Desc)
		}
		return
	}
	if *nfsList {
		out, err := c.ListNFSExports()
		must(err)
		fmt.Print(out)
		return
	}
	if *create != "" {
		must(c.CreateShare(*create, "", "created via synology-mcp"))
		fmt.Println("created", *create)
		return
	}
	if *setnfs != "" {
		out, err := c.SetNFSExport(*setnfs, *cidr, *rw, *nrs)
		must(err)
		fmt.Print(out)
		return
	}
	if *del != "" {
		must(c.DeleteShare(*del))
		out, _ := c.RemoveNFSExport(*del)
		fmt.Println("deleted", *del, "|", out)
		return
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "synology-mcp", Version: "0.1.0"}, nil)

	mcp.AddTool(srv, &mcp.Tool{Name: "list_shares",
		Description: "List Synology shared folders (name, volume path, description)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ empty) (*mcp.CallToolResult, ListSharesOut, error) {
			sh, err := c.ListShares()
			if err != nil {
				return nil, ListSharesOut{}, err
			}
			out := ListSharesOut{}
			for _, s := range sh {
				out.Shares = append(out.Shares, ShareView{s.Name, s.VolPath, s.Desc})
			}
			return nil, out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_share",
		Description: "Get details for one shared folder by name."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in GetShareIn) (*mcp.CallToolResult, GetShareOut, error) {
			raw, err := c.GetShare(in.Name)
			if err != nil {
				return nil, GetShareOut{}, err
			}
			return nil, GetShareOut{Raw: raw}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "create_shared_folder",
		Description: "Create a new Synology shared folder (default volume /volume1). WRITE operation — creates real infrastructure."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in CreateIn) (*mcp.CallToolResult, CreateOut, error) {
			if err := c.CreateShare(in.Name, in.VolPath, in.Description); err != nil {
				return nil, CreateOut{}, err
			}
			return nil, CreateOut{Created: in.Name}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_nfs_export",
		Description: "Add an NFS export rule for a share over SSH (idempotent). WRITE operation. no_root_squash + read_write loosen security — set deliberately."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in NFSIn) (*mcp.CallToolResult, NFSOut, error) {
			res, err := c.SetNFSExport(in.Share, in.ClientCIDR, in.ReadWrite, in.NoRootSquash)
			if err != nil {
				return nil, NFSOut{}, err
			}
			return nil, NFSOut{Result: res}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_nfs_exports",
		Description: "List current NFS exports (/etc/exports) over SSH."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ empty) (*mcp.CallToolResult, NFSListOut, error) {
			out, err := c.ListNFSExports()
			if err != nil {
				return nil, NFSListOut{}, err
			}
			return nil, NFSListOut{Exports: out}, nil
		})

	transport := &mcp.IOTransport{Reader: os.Stdin, Writer: nopWriteCloser{os.Stdout}}
	if err := srv.Run(context.Background(), transport); err != nil {
		log.Fatal(err)
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
