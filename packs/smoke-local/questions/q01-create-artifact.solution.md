Write the marker string to `artifact.txt`:

```sh
printf '%s\n' '${{ .outputs.expected_marker }}' > "${{ .outputs.workdir }}/artifact.txt"
```
