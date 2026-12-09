globalThis.__PB_EMAIL__ = {
	render(name, props) {
		if (name === "welcome") {
			return {
				html: "<h1>Hello " + (props && props.name ? props.name : "world") + "</h1>",
				text: "Hello " + (props && props.name ? props.name : "world"),
				subject: "Welcome " + (props && props.name ? props.name : "world"),
			};
		}
		throw new Error("pbssr/email: unknown template: " + name);
	},
	list() {
		return [{ name: "welcome" }];
	}
};
