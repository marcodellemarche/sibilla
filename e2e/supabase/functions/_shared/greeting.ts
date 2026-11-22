// Shared by the functions under this directory. A deploy has to upload it too,
// under the path the CLI names it with.
export function greeting(name: string): string {
	return `hello ${name} from the shared module`;
}
