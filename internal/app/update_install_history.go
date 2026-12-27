package app

import (
	"fmt"
)

func installReceiptName(number int) string {
	return fmt.Sprintf("change-%04d.json", number)
}
