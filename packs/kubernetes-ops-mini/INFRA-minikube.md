# Lab environment

You work on the **workstation**, a virtual machine that is also the only node of a Kubernetes cluster. Its `kubectl` command is connected to the cluster, and `k` is short for `kubectl`.

| What | Where |
| --- | --- |
| Namespace for every task | `shop` |
| Folder for your files | `/workspace` |

The namespace already exists. To use it without typing `-n shop` each time:

```sh
kubectl config set-context --current --namespace=shop
```

You can write files in the editor, or use `vi`.
