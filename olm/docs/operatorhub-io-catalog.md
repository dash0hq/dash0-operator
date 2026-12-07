# Installation from the OperatorHub.io Catalog

On Kubernetes clusters with the upstream installation of OLM, the Dash0 operator is available in the catalog of
[OperatorHub.io](https://operatorhub.io/operator/dash0-operator), which OLM provides as `operatorhubio-catalog`.
Installing from the OperatorHub.io catalog is an alternative to adding the Dash0 catalog as described in
[Installation via the Operator Lifecycle Manager (OLM)](installation.md).
Each operator version in the OperatorHub.io catalog is the same as in the Dash0 catalog, so everything in that guide
applies to an installation from the OperatorHub.io catalog as well, except for the differences described here.

## Table of Contents

- [Prerequisites](#prerequisites)
- [Creating the Operator Namespace](#creating-the-operator-namespace)
- [Installing via the CLI](#installing-via-the-cli)
- [Configuration](#configuration)
- [Upgrading](#upgrading)
- [Uninstallation](#uninstallation)

## Prerequisites

* The catalog `operatorhubio-catalog` in the namespace `olm`, which the upstream installation of OLM creates, for
  example the installation with the first command of the install dialog of OperatorHub.io.
  The following command lists the operator package if the catalog provides it:
  ```console
  kubectl get packagemanifests \
    --namespace olm \
    --selector catalog=operatorhubio-catalog \
    --field-selector metadata.name=dash0-operator
  ```
  If it prints `No resources found`, the cluster does not have the OperatorHub.io catalog, which is the case on Red Hat
  OpenShift, for example.
  Install the operator from the Dash0 catalog instead, see
  [Installation via the Operator Lifecycle Manager (OLM)](installation.md).
* The nodes can pull images from `quay.io`, which hosts the OperatorHub.io catalog and the operator bundle it contains,
  and from `ghcr.io`, which hosts the images of the operator and of the workloads it manages.
* The other [prerequisites](installation.md#prerequisites) of the OLM installation, in particular no Helm installation
  of the Dash0 operator in the cluster.

## Creating the Operator Namespace

The second command of the install dialog on the
[page of the Dash0 operator](https://operatorhub.io/operator/dash0-operator) installs the operator into the namespace
`operators`, which OLM provides for the operators of all vendors and labels with the Pod Security Standard `baseline`.
The operator and its `ClusterServiceVersion` look healthy there, but the API server rejects the pods of the collector
DaemonSet, which reads the log files of the pods from the nodes via `hostPath` volumes.
Do not run that command (`kubectl create -f https://operatorhub.io/install/dash0-operator.yaml`), and install the Dash0
operator into a namespace of its own instead.
This guide uses the namespace `dash0-system`.

Create the namespace before the installation, and allow privileged pods in it, as described in
[Creating the Operator Namespace](installation.md#creating-the-operator-namespace):

```console
kubectl create namespace dash0-system
kubectl label namespace dash0-system pod-security.kubernetes.io/enforce=privileged --overwrite
```

If the operator has already been installed with the command of the install dialog, remove it first.
Removing it deletes the `Dash0OperatorConfiguration` and all `Dash0Monitoring` resources.
Keep their manifests, and apply them again after the operator has been installed as described below.
Follow steps 1 and 2 of [Uninstallation](installation.md#uninstallation), then delete the `Subscription` and the
`ClusterServiceVersion` in the namespace `operators`:

```console
current_csv=$(kubectl get subscription my-dash0-operator --namespace operators -o jsonpath='{.status.currentCSV}')
installed_csv=$(kubectl get subscription my-dash0-operator --namespace operators -o jsonpath='{.status.installedCSV}')
kubectl delete subscription my-dash0-operator --namespace operators
kubectl delete clusterserviceversion "$current_csv" "$installed_csv" --namespace operators --ignore-not-found
```

Do not delete the namespace `operators`, it belongs to OLM.
If you have created the secret with the Dash0 authorization token in the namespace `operators`, delete it there and
create it in the new operator namespace.

## Installing via the CLI

The `OperatorGroup` and the `Subscription` are the same as in
[Creating the OperatorGroup and the Subscription](installation.md#creating-the-operatorgroup-and-the-subscription),
except that the `Subscription` refers to the channel `stable` of the catalog `operatorhubio-catalog` in the namespace
`olm`.
Create a file `dash0-operator-subscription.yaml` with the following content:

```yaml
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: dash0-operator
  namespace: dash0-system
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: dash0-operator
  namespace: dash0-system
spec:
  name: dash0-operator
  channel: stable
  source: operatorhubio-catalog
  sourceNamespace: olm
  installPlanApproval: Automatic
```

Apply it:

```console
kubectl apply -f dash0-operator-subscription.yaml
```

The installation is complete when the `ClusterServiceVersion` of the operator has the phase `Succeeded`:

```console
kubectl get clusterserviceversions --namespace dash0-system
```

## Configuration

Once the installation is complete, configure the operator as described in
[Initial Configuration](installation.md#initial-configuration) and [Configuration](installation.md#configuration).

The `Subscription` examples in the OLM installation guide refer to the Dash0 catalog (`channel: stable-v0`,
`source: dash0-operator-catalog`, `sourceNamespace: dash0-system`).
When changing the `Subscription`, for example to set
[operator settings via environment variables](installation.md#operator-settings-via-the-subscription), keep
`channel: stable`, `source: operatorhubio-catalog` and `sourceNamespace: olm`.

## Upgrading

Upgrades work as described in [Upgrading](installation.md#upgrading), with the following differences:

* A new operator version is added to the OperatorHub.io catalog some time after its release, since each version goes
  through the publishing pipeline of the OperatorHub.io catalog.
  The Dash0 catalog can therefore contain newer versions than the OperatorHub.io catalog.
* The upstream installation of OLM checks the OperatorHub.io catalog for new versions every 60 minutes.
  This interval takes the place of the `registryPoll.interval` of the Dash0 catalog.
* There is no variant of the OperatorHub.io catalog that is fixed to one operator version, like the Dash0 catalog image
  with a full version tag.
  To decide when the operator is upgraded, use `installPlanApproval: Manual`.
* Each version in the channel `stable` only replaces the version before it.
  If the catalog has several versions that are newer than the installed one, OLM upgrades to each of them, one after
  the other, instead of directly to the newest one.
  With `installPlanApproval: Manual`, each of these upgrades has its own `InstallPlan`, which has to be approved.

## Uninstallation

Uninstall the operator as described in [Uninstallation](installation.md#uninstallation).
Deleting the namespace `dash0-system` afterwards removes the `OperatorGroup`.
The OperatorHub.io catalog belongs to the OLM installation and is not affected.
