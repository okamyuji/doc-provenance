plugins {
    alias(libs.plugins.kotlin.jvm) apply false
    alias(libs.plugins.kover) apply false
    alias(libs.plugins.detekt) apply false
    alias(libs.plugins.ktlint) apply false
    alias(libs.plugins.pitest) apply false
}

val catalog = libs

// `modules` is a grouping directory; only leaf projects hold Kotlin sources.
configure(subprojects.filter { it.childProjects.isEmpty() }) {
    apply(plugin = "org.jetbrains.kotlin.jvm")
    apply(plugin = "org.jetbrains.kotlinx.kover")
    apply(plugin = "io.gitlab.arturbosch.detekt")
    apply(plugin = "org.jlleitschuh.gradle.ktlint")
    apply(plugin = "info.solidsoft.pitest")

    repositories {
        mavenCentral()
    }

    extensions.configure<org.jetbrains.kotlin.gradle.dsl.KotlinJvmProjectExtension> {
        jvmToolchain(21)
    }

    dependencies {
        "testImplementation"(catalog.kotest.runner)
        "testImplementation"(catalog.kotest.assertions)
    }

    tasks.withType<Test>().configureEach {
        useJUnitPlatform()
    }

    extensions.configure<io.gitlab.arturbosch.detekt.extensions.DetektExtension> {
        buildUponDefaultConfig = true
        config.setFrom(rootProject.file("config/detekt/detekt.yml"))
    }

    // Threshold 1 (config/detekt/complexity.yml) makes detekt list every function;
    // maxIssues = -1 stops that listing from failing the task.
    tasks.register<io.gitlab.arturbosch.detekt.Detekt>("detektComplexity") {
        description = "Reports cyclomatic complexity of every function for scripts/kotlin-crap.py."
        setSource(files("src/main/kotlin"))
        config.setFrom(rootProject.file("config/detekt/complexity.yml"))
        buildUponDefaultConfig = false
        reports {
            xml.required.set(true)
            xml.outputLocation.set(layout.buildDirectory.file("reports/detekt/complexity.xml"))
            html.required.set(false)
            txt.required.set(false)
            sarif.required.set(false)
            md.required.set(false)
        }
    }

    extensions.configure<org.jlleitschuh.gradle.ktlint.KtlintExtension> {
        version.set(catalog.versions.ktlint)
    }

    extensions.configure<kotlinx.kover.gradle.plugin.dsl.KoverProjectExtension> {
        reports.verify.rule {
            minBound(80)
        }
    }

    extensions.configure<info.solidsoft.gradle.pitest.PitestPluginExtension> {
        pitestVersion.set(catalog.versions.pitest)
        junit5PluginVersion.set(catalog.versions.pitestJunit5)
        targetClasses.set(setOf("dev.docprovenance.*"))
        // Kotlin compiler-generated null checks and intrinsics have no source to test.
        avoidCallsTo.set(setOf("kotlin.jvm.internal"))
        mutationThreshold.set(100)
        coverageThreshold.set(100)
        outputFormats.set(setOf("XML", "HTML"))
    }
}
