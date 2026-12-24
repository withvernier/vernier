package deskcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/vernieruri"
)

// URICmd handles syntax-level operations on Vernier resource URIs.
type URICmd struct {
	Parse     URIParseCmd     `cmd:"" help:"Разобрать URI ресурса в JSON."`
	Format    URIFormatCmd    `cmd:"" help:"Собрать URI ресурса из JSON, возвращаемого командой parse."`
	Validate  URIValidateCmd  `cmd:"" help:"Проверить синтаксис URI ресурса."`
	Normalize URINormalizeCmd `cmd:"" help:"Привести URI ресурса к форме Display."`
}

type URIParseCmd struct {
	URI string `arg:"" name:"uri" help:"URI ресурса Vernier."`
}

func (c *URIParseCmd) Run(r *Context) error {
	parsed, err := vernieruri.Parse(c.URI)
	if err != nil {
		return err
	}
	return deskclient.EncodeJSON(r.Out, parsed, r.Pretty)
}

type URIFormatCmd struct {
	JSON string `arg:"" name:"json" help:"JSON из команды parse или '-' для чтения из stdin."`
}

func (c *URIFormatCmd) Run(r *Context) error {
	var input io.Reader = strings.NewReader(c.JSON)
	if c.JSON == "-" {
		input = r.In
	}
	dec := json.NewDecoder(input)
	dec.DisallowUnknownFields()
	var parsed vernieruri.ParsedURI
	if err := dec.Decode(&parsed); err != nil {
		return vernieruri.InvalidURI
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return vernieruri.InvalidURI
	}
	return writeDisplayURI(r.Out, parsed)
}

type URIValidateCmd struct {
	URI string `arg:"" name:"uri" help:"URI ресурса Vernier."`
}

func (c *URIValidateCmd) Run(r *Context) error {
	if _, err := vernieruri.Parse(c.URI); err != nil {
		return err
	}
	return r.WriteJSON(object{"valid": true}, nil)
}

type URINormalizeCmd struct {
	URI string `arg:"" name:"uri" help:"URI ресурса Vernier."`
}

func (c *URINormalizeCmd) Run(r *Context) error {
	parsed, err := vernieruri.Parse(c.URI)
	if err != nil {
		return err
	}
	return writeDisplayURI(r.Out, parsed)
}

func writeDisplayURI(out io.Writer, parsed vernieruri.ParsedURI) error {
	uri, err := vernieruri.Display(parsed)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, uri)
	return err
}
