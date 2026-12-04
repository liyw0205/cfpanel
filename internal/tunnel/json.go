package tunnel

import "encoding/json"

func jsonUnmarshal(data []byte, value any) error { return json.Unmarshal(data, value) }
func sortViews(items []View) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].Name < items[j-1].Name; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
