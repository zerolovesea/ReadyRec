// Package cli 让各个子命令独立解析参数，共用帮助和错误处理规则。
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

var ErrUsage = errors.New("参数有误")

type Command struct {
	*flag.FlagSet
	Out io.Writer
}

func New(name string, out, diagnostics io.Writer) *Command {
	f := flag.NewFlagSet("readyrec "+name, flag.ContinueOnError)
	f.SetOutput(diagnostics)
	return &Command{FlagSet: f, Out: out}
}

func (c *Command) Invalid() error {
	c.Usage()
	return ErrUsage
}

// Parse 在执行前拒绝多余的位置参数，避免误用默认工作区。
func (c *Command) Parse(args []string) error {
	if err := c.FlagSet.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		// FlagSet 已经打印错误和用法。
		return ErrUsage
	}
	if c.NArg() != 0 {
		return c.Invalid()
	}
	return nil
}

// ParseOperation 解析必须指定操作名称的命令，如 spark poll。
func (c *Command) ParseOperation(args []string, operations ...string) (string, error) {
	c.Usage = func() {
		fmt.Fprintf(c.Output(), "用法  %s %s [参数]\n", c.Name(), strings.Join(operations, "|"))
		c.PrintDefaults()
	}
	if len(args) == 0 {
		return "", c.Invalid()
	}
	if args[0] == "-h" || args[0] == "--help" {
		c.Usage()
		return "", flag.ErrHelp
	}
	if !slices.Contains(operations, args[0]) {
		return "", c.Invalid()
	}
	return args[0], c.Parse(args[1:])
}
