# Installation from the OpenShift Community Catalog

On Red Hat OpenShift, the Dash0 operator is available in the community catalog that OpenShift ships with, which the web
console shows as "Community Operators".
Installing from the community catalog is an alternative to adding the Dash0 catalog as described in
[Installation via the Operator Lifecycle Manager (OLM)](installation.md).
Both catalogs provide the same operator package, so everything in that guide applies to an installation from the
community catalog as well, except for the differences described here.

## Table of Contents

- [Prerequisites](#prerequisites)
- [Creating the Operator Namespace](#creating-the-operator-namespace)
- [Installing via the Web Console](#installing-via-the-web-console)
- [Installing via the CLI](#installing-via-the-cli)
- [Configuration](#configuration)
- [Upgrading](#upgrading)
- [Uninstallation](#uninstallation)

## Prerequisites

* Red Hat OpenShift 4.13 or later.
* The community catalog is enabled in the cluster, which is the default.
  The following command lists the operator package if the community catalog provides it:
  ```console
  oc get packagemanifests \
    --namespace openshift-marketplace \
    --selector catalog=community-operators \
    --field-selector metadata.name=dash0-operator
  ```
  If it prints `No resources found`, the community catalog of the cluster does not provide the operator.
  Install the operator from the Dash0 catalog instead, see
  [Installation via the Operator Lifecycle Manager (OLM)](installation.md).
* The nodes can pull images from `quay.io`, which hosts the operator bundle of the community catalog, and from
  `ghcr.io`, which hosts the images of the operator and of the workloads it manages.
* The other [prerequisites](installation.md#prerequisites) of the OLM installation, in particular no Helm installation
  of the Dash0 operator in the cluster.

## Creating the Operator Namespace

The web console proposes to install the operator into the namespace `openshift-operators`, which OpenShift provides for
the operators of all vendors.
Do not use `openshift-operators`, and install the Dash0 operator into a namespace of its own instead, as on other
clusters.
The operator runs its OpenTelemetry collectors in this namespace, the secret with the Dash0 authorization token is
created in this namespace, and the update approval "Manual" applies to all operators of a namespace.
This guide uses the namespace `dash0-system`.

Create the namespace before the installation, and allow privileged pods in it, as described in
[Creating the Operator Namespace](installation.md#creating-the-operator-namespace):

```console
oc create namespace dash0-system
oc label namespace dash0-system pod-security.kubernetes.io/enforce=privileged --overwrite
```

## Installing via the Web Console

1. Open "Ecosystem → Software Catalog" in the web console ("Operators → OperatorHub" in OpenShift 4.19 and earlier).
2. Type `Dash0` into the "Filter by keyword" box and select "Dash0 Operator".
   The console shows a notice that Red Hat does not certify community operators.
3. Click "Install".
4. On the page "Install Operator", set the following:
   * "Update channel": `stable-v0`, the default.
   * "Installation mode": "All namespaces on the cluster", the only installation mode the operator supports.
   * "Installed Namespace": `dash0-system` instead of the proposed `openshift-operators`.
   * "Update approval": "Automatic" or "Manual", see [Upgrading](#upgrading).
5. Click "Install".
   With the update approval "Manual", the installation only starts once the install plan has been approved on the
   page "Install Plan" of the console.

The console creates an `OperatorGroup` in the namespace `dash0-system`, unless the namespace has one already, and a
`Subscription` with the name `dash0-operator`.
The installation is complete when the operator has the status "Succeeded" in the namespace `dash0-system` under
"Ecosystem → Installed Operators" ("Operators → Installed Operators" in OpenShift 4.19 and earlier).

## Installing via the CLI

The `OperatorGroup` and the `Subscription` are the same as in
[Creating the OperatorGroup and the Subscription](installation.md#creating-the-operatorgroup-and-the-subscription),
except that the `Subscription` refers to the community catalog `community-operators` in the namespace
`openshift-marketplace`.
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
  channel: stable-v0
  source: community-operators
  sourceNamespace: openshift-marketplace
  installPlanApproval: Automatic
```

Apply it:

```console
oc apply -f dash0-operator-subscription.yaml
```

The installation is complete when the `ClusterServiceVersion` of the operator has the phase `Succeeded`:

```console
oc get clusterserviceversions --namespace dash0-system
```

## Configuration

Once the installation is complete, configure the operator as described in
[Initial Configuration](installation.md#initial-configuration) and [Configuration](installation.md#configuration).

The `Subscription` examples in the OLM installation guide refer to the Dash0 catalog (`source: dash0-operator-catalog`,
`sourceNamespace: dash0-system`).
When changing the `Subscription`, for example to set
[operator settings via environment variables](installation.md#operator-settings-via-the-subscription), keep
`source: community-operators` and `sourceNamespace: openshift-marketplace`.
To edit the `Subscription` that the web console has created, run:

```console
oc edit subscription dash0-operator --namespace dash0-system
```

## Upgrading

Upgrades work as described in [Upgrading](installation.md#upgrading), with the following differences:

* A new operator version is added to the community catalog some time after its release, since each version goes
  through the publishing pipeline of the community catalog.
  The Dash0 catalog can therefore contain newer versions than the community catalog.
* OpenShift checks the community catalog for new versions every 4 hours (every 10 minutes in OpenShift 4.17 and
  earlier).
  This interval takes the place of the `registryPoll.interval` of the Dash0 catalog.
* There is no variant of the community catalog that is fixed to one operator version, like the Dash0 catalog image with
  a full version tag.
  To decide when the operator is upgraded, use the update approval "Manual" (`installPlanApproval: Manual`).

## Uninstallation

Uninstall the operator as described in [Uninstallation](installation.md#uninstallation).
The commands there also work for a `Subscription` created by the web console, since it has the name `dash0-operator`
as well.
Deleting the namespace `dash0-system` afterwards removes the `OperatorGroup`.
The community catalog belongs to OpenShift and is not affected.
