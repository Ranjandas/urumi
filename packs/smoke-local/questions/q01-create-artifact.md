Create a file named `artifact.txt` inside `${{ .outputs.workdir }}` containing the exact marker string:

```text
${{ .outputs.expected_marker }}
```
