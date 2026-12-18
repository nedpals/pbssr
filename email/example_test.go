package email_test

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/runtime"
)

func ExampleNew() {
	type welcomeProps struct {
		Name string `json:"name"`
	}
	welcomeEmail := email.NewTemplate[welcomeProps]("welcome")

	renderer := email.New(email.Config{
		Runtime: runtime.Config{Execution: runtime.Fresh(),
			Bundle: runtime.BundleBytes("entry-email.cjs", []byte(`
				globalThis.__PB_EMAIL__ = {
					list() {
						return [{ name: "welcome" }];
					},
					render(name, props) {
						if (name !== "welcome") {
							const err = new Error("unknown template");
							err.code = "PBSSR_EMAIL_TEMPLATE_NOT_FOUND";
							throw err;
						}
						return {
							subject: "Welcome, " + props.name,
							html: "<p>Hello " + props.name + "</p>",
							text: "Hello " + props.name,
						};
					},
				};
			`)),
		},
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = renderer.Shutdown(ctx)
	}()

	msg, err := welcomeEmail.Render(context.Background(), renderer, welcomeProps{Name: "Ada"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(msg.Subject)
	fmt.Println(msg.Text)
	// Output:
	// Welcome, Ada
	// Hello Ada
}
