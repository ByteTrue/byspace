// On Windows, report the size seen by the foreground console program in place of stty.
package main

import (
	"bufio"
	"fmt"
	"os"

	"golang.org/x/term"
)

func main() {
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
		if err != nil {
			panic(err)
		}
		fmt.Println(input.Text(), rows, cols)
	}
}
