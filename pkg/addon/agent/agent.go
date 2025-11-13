package agent

import (
	"context"
	"time"

	"github.com/openshift/library-go/pkg/controller/controllercmd"
	"github.com/openshift/library-go/pkg/controller/factory"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"

	apiv1alpha2 "open-cluster-management.io/api/cluster/v1alpha1"

	corev1informers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/openshift/library-go/pkg/operator/events"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/clock"
	"open-cluster-management.io/addon-framework/pkg/lease"
	"open-cluster-management.io/addon-framework/pkg/version"
	clientset "open-cluster-management.io/api/client/cluster/clientset/versioned"
	clusterinformers "open-cluster-management.io/api/client/cluster/informers/externalversions"
	clusterinformers1 "open-cluster-management.io/api/client/cluster/informers/externalversions/cluster/v1alpha1"
	"open-cluster-management.io/api/client/cluster/listers/cluster/v1alpha1"
)

const AddOnPlacementScoresName = "resource-usage-score"

func NewAgentCommand(addonName string) *cobra.Command {
	o := NewAgentOptions(addonName)
	cmd := controllercmd.
		NewControllerCommandConfig("tenant-usage-collect-addon", version.Get(), o.RunAgent, clock.RealClock{}).
		NewCommand()
	cmd.Use = "agent"
	cmd.Short = "Start the addon agent"
	return cmd
}

type Options struct {
	HubKubeconfigFile string
	SpokeClusterName  string
	AddonName         string
	AddonNamespace    string
}

func NewAgentOptions(addonName string) *Options {
	return &Options{AddonName: addonName}
}

func (o *Options) AddFlags(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&o.HubKubeconfigFile, "hub-kubeconfig", o.HubKubeconfigFile, "Location of kubeconfig file to connect to hub cluster")
	flags.StringVar(&o.SpokeClusterName, "cluster-name", o.SpokeClusterName, "Name of spoke cluster.")
	flags.StringVar(&o.AddonNamespace, "addon-namespace", o.AddonNamespace, "Installation namespace of addon.")
}

func (o *Options) RunAgent(ctx context.Context, controllerContext *controllercmd.ControllerContext) error {
	spokeKubeClient, err := kubernetes.NewForConfig(controllerContext.KubeConfig)
	if err != nil {
		return err
	}

	hubRestConfig, err := clientcmd.BuildConfigFromFlags("", o.HubKubeconfigFile)
	if err != nil {
		return err
	}

	hubClusterClient, err := clientset.NewForConfig(hubRestConfig)
	if err != nil {
		return nil
	}

	spokeKubeInformerFactory := informers.NewSharedInformerFactory(spokeKubeClient, 10*time.Minute)
	clusterInformers := clusterinformers.NewSharedInformerFactoryWithOptions(hubClusterClient, 10*time.Minute, clusterinformers.WithNamespace(o.SpokeClusterName))

	agent := newAgentController(
		spokeKubeClient,
		hubClusterClient,
		clusterInformers.Cluster().V1alpha1().AddOnPlacementScores(),
		o.SpokeClusterName,
		o.AddonName,
		o.AddonNamespace,
		controllerContext.EventRecorder,
		spokeKubeInformerFactory.Core().V1().Nodes(),
		spokeKubeInformerFactory.Core().V1().Pods(),
	)

	leaseUpdater := lease.NewLeaseUpdater(
		spokeKubeClient,
		o.AddonName,
		o.AddonNamespace,
	)

	go clusterInformers.Start(ctx.Done())
	go spokeKubeInformerFactory.Start(ctx.Done())
	go agent.Run(ctx, 1)
	go leaseUpdater.Start(ctx)

	<-ctx.Done()
	return nil
}

type agentController struct {
	spokeKubeClient           kubernetes.Interface
	hubKubeClient             clientset.Interface
	AddOnPlacementScoreLister v1alpha1.AddOnPlacementScoreLister
	clusterName               string
	addonName                 string
	addonNamespace            string
	recorder                  events.Recorder
	nodeInformer              corev1informers.NodeInformer
	podInformer               corev1informers.PodInformer
}

func newAgentController(
	spokeKubeClient kubernetes.Interface,
	hubKubeClient clientset.Interface,
	addOnPlacementScoreInformer clusterinformers1.AddOnPlacementScoreInformer,
	clusterName string,
	addonName string,
	addonNamespace string,
	recorder events.Recorder,
	nodeInformer corev1informers.NodeInformer,
	podInformer corev1informers.PodInformer,
) factory.Controller {
	c := &agentController{
		spokeKubeClient:           spokeKubeClient,
		hubKubeClient:             hubKubeClient,
		AddOnPlacementScoreLister: addOnPlacementScoreInformer.Lister(),
		clusterName:               clusterName,
		addonName:                 addonName,
		addonNamespace:            addonNamespace,
		recorder:                  recorder,
		nodeInformer:              nodeInformer,
		podInformer:               podInformer,
	}
	return factory.New().WithInformersQueueKeyFunc(
		func(obj runtime.Object) string {
			key, _ := cache.MetaNamespaceKeyFunc(obj)
			return key
		}, addOnPlacementScoreInformer.Informer()).
		WithBareInformers(podInformer.Informer(), nodeInformer.Informer()).
		WithSync(c.sync).
		ResyncEvery(time.Second*60).
		ToController("score-agent-controller", recorder)
}

func (c *agentController) sync(ctx context.Context, syncCtx factory.SyncContext) error {
	score := NewScore(c.nodeInformer, c.podInformer)
	cpuScore, memScore, err := score.calculateScore()
	if err != nil {
		return err
	}

	items := []apiv1alpha2.AddOnPlacementScoreItem{
		{
			Name:  "cpuAvailable",
			Value: cpuScore,
		},
		{
			Name:  "memAvailable",
			Value: memScore,
		},
	}

	addonPlacementScore, err := c.AddOnPlacementScoreLister.AddOnPlacementScores(c.clusterName).Get(AddOnPlacementScoresName)
	switch {
	case errors.IsNotFound(err):
		addonPlacementScore = &apiv1alpha2.AddOnPlacementScore{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: c.clusterName,
				Name:      AddOnPlacementScoresName,
			},
			Status: apiv1alpha2.AddOnPlacementScoreStatus{
				Scores: items,
			},
		}
		_, err = c.hubKubeClient.ClusterV1alpha1().AddOnPlacementScores(c.clusterName).Create(ctx, addonPlacementScore, metav1.CreateOptions{})
		if err != nil {
			return err
		}
		return nil
	case err != nil:
		return err
	}

	addonPlacementScore.Status.Scores = items
	_, err = c.hubKubeClient.ClusterV1alpha1().AddOnPlacementScores(c.clusterName).UpdateStatus(ctx, addonPlacementScore, metav1.UpdateOptions{})

	return nil
}
