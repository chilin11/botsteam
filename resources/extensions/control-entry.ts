// The file Pi loads. Pi compiles TypeScript again in every Run, so this stays
// tiny; control.cjs is generated from control*.ts and runs as it is. Pi's own
// packages resolve only through an import() in a file Pi compiled.
import control from "./control.cjs";
export default (pi: any) => control(pi, (name: string) => import(name));
