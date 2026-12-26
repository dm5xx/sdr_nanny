#include "updater.h"

#include <QJsonDocument>
#include <QSettings>

static constexpr int firstLook = 15'000;           // ms after the start: the radio comes first
static constexpr int nextLook = 6 * 3600 * 1000;   // ms

Updater::Updater(const QString &e, QObject *parent) : QObject(parent), engine(e) {
    timer.setSingleShot(true);
    connect(&timer, &QTimer::timeout, this, &Updater::look);
    connect(&process, &QProcess::errorOccurred, this, &Updater::notStarted);
    connect(&process, &QProcess::finished, this, [this] {
        const auto o = QJsonDocument::fromJson(process.readAllStandardOutput()).object();
        timer.start(nextLook);
        if (mode == "aus" && !o["Ready"].toBool())
            return;
        if (o.isEmpty() || !o["Error"].toString().isEmpty()) {
            emit problem(o.isEmpty() ? tr("keine Antwort") : o["Error"].toString());
            return;
        }
        if (o["Newer"].toBool()) {
            found = o;
            emit changed();
        }
    });
}

void Updater::notStarted(QProcess::ProcessError e) {
    if (e != QProcess::FailedToStart)
        return; // finished comes, too
    timer.start(nextLook);
    emit problem(process.errorString());
}

Updater::~Updater() {
    process.disconnect(this);
    process.kill(); // what is downloaded only in part is never used
    process.waitForFinished(2000);
}

void Updater::setMode(const QString &m) {
    if (m == mode)
        return;
    mode = m;
    m == "aus" ? timer.stop() : timer.start(firstLook);
}

void Updater::look() {
    if (mode != "aus" && !ready())
        run(automatic() ? "fetch" : "look");
}

void Updater::fetch() { run("fetch"); }

void Updater::failed() {
    gaveUp = true;
    emit changed();
}

void Updater::run(const QString &step) {
    if (process.state() == QProcess::NotRunning) {
        process.start(engine, {"-update-run=" + step});
        process.closeWriteChannel();
    }
}

QString Updater::aetherVersion() {
    if (qEnvironmentVariableIsSet("SDR_NANNY_AETHER"))
        return qEnvironmentVariable("SDR_NANNY_AETHER");
    for (const auto root : {"HKEY_CURRENT_USER", "HKEY_LOCAL_MACHINE"}) {
        QSettings all(QString(root) + "\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall", QSettings::Registry64Format);
        for (const auto &key : all.childGroups())
            if (all.value(key + "/DisplayName").toString().startsWith("AetherSDR"))
                return all.value(key + "/DisplayVersion").toString();
    }
    return {};
}
