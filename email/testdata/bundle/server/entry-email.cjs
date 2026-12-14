globalThis.__PB_EMAIL__ = {
	render(name, props) {
		if (name === "welcome") {
			return {
				html: "<h1>Hello " + (props && props.name ? props.name : "world") + "</h1>",
				text: "Hello " + (props && props.name ? props.name : "world"),
				subject: "Welcome " + (props && props.name ? props.name : "world"),
			};
		}
		throw Object.assign(new Error("no such template"), {code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND"});
	},
	list() {
		return [{ name: "welcome" }];
	}
};
