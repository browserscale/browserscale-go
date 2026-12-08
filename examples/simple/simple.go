package main

import (
	"context"
	"fmt"
	"time"

	"github.com/browserscale/browserscale-go"
)

const (
	apiKey        = "API_KEY"
	proxyHost     = "PROXY_HOST"
	proxyPort     = 1234
	proxyUsername = "PROXY_USERNAME"
	proxyPassword = "PROXY_PASSWORD"
)

func main() {
	ctx := context.Background()

	client := browserscale.NewClient(apiKey)
	browser, err := client.Rent(ctx, browserscale.RentOptions{
		Duration: time.Minute,
		Proxy:    browserscale.Proxy{Host: proxyHost, Port: proxyPort, Username: proxyUsername, Password: proxyPassword},
	})
	if err != nil {
		fmt.Println("rent:", err)
		return
	}
	defer browser.Close()

	// The device the session is to a page. Its Token, given to a later rent
	// as RentOptions.Identity, is the same device again.
	id := browser.Identity()
	fmt.Println("session:", browser.SessionId())
	fmt.Printf("device: %d cores, %d GB, %dx%d, %s, identity %s\n",
		id.Cores, id.MemoryGB, id.ScreenWidth, id.ScreenHeight, id.Locale, id.Token)

	page, err := browser.CreatePage(ctx)
	if err != nil {
		fmt.Println("create page:", err)
		return
	}

	if _, err := page.Navigate(ctx, "https://example.com", 30000); err != nil {
		fmt.Println("navigate:", err)
		return
	}

	wr, err := page.Wait(ctx, browserscale.CSS(`a[href="https://iana.org/domains/example"]`))
	if err != nil {
		fmt.Println("wait:", err)
		return
	}
	el := wr.Element
	fmt.Printf("wait matched index=%d frame=%s (main=%v) visible=%v bounds=%v\n",
		wr.Index, el.Frame.URL, el.Frame.Main, el.IsVisible, el.Bounds)

	// The wait's result names the element it found; click exactly that one.
	if _, err := page.Click(ctx, el.Ref); err != nil {
		fmt.Println("click:", err)
		return
	}

	if _, err := page.Wait(ctx, browserscale.CSS(`.help-article`)); err != nil {
		fmt.Println("wait:", err)
		return
	}

	fmt.Println("Test completed successfully")
}
